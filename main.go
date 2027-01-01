package main

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"net/http"
	"os"
	goruntime "runtime"
	"sync"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed frontend/*
var assets embed.FS

type App struct {
	ctx          context.Context
	db           *sql.DB
	dbErr        error
	scanMu       sync.Mutex
	scanRoot     string
	scanDirPaths []string
	scanDirs     map[string]os.FileInfo
	clipboardMu  sync.Mutex
	mediaMu      sync.RWMutex
	media        map[string]string
}

func main() {
	a := &App{}
	a.db, a.dbErr = openLibrary()
	if a.db != nil {
		defer a.db.Close()
	}
	// The tray window must belong to the thread running Wails' message loop.
	goruntime.LockOSThread()
	defer goruntime.UnlockOSThread()
	tray := newSystemTray()
	defer tray.destroy()
	err := wails.Run(&options.App{
		Title: "LocalSnap",
		Width: 1280, Height: 830, MinWidth: 800, MinHeight: 560,
		Frameless:        true,
		DisableResize:    false,
		BackgroundColour: options.NewRGB(0x15, 0x17, 0x1c),
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop: true,
		},
		AssetServer: &assetserver.Options{
			Assets:  assets,
			Handler: http.HandlerFunc(a.serveMedia),
		},
		OnStartup: func(ctx context.Context) {
			a.ctx = ctx
			tray.start(ctx)
		},
		OnBeforeClose: tray.beforeClose,
		Bind:          []interface{}{a},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动 LocalSnap 失败：", err)
	}
}

const defaultRequest = "请分析以下交易截图，归纳其中共同的做空特征，并结合具体截图说明入场信号和风险。"

type Preferences struct {
	Root      string `json:"root"`
	Waterfall bool   `json:"waterfall"`
	Request   string `json:"request"`
}

func (a *App) Init() (Preferences, error) {
	p := Preferences{Request: defaultRequest}
	if a.dbErr != nil {
		return p, a.dbErr
	}
	rows, err := a.db.Query("SELECT key,value FROM settings")
	if err != nil {
		return p, fmt.Errorf("读取设置失败：%w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return p, err
		}
		switch key {
		case "root":
			p.Root = value
		case "waterfall":
			p.Waterfall = value == "1"
		case "ai_request":
			p.Request = value
		}
	}
	if len(os.Args) > 1 && os.Args[1] != "" {
		p.Root = os.Args[1]
	}
	return p, rows.Err()
}

func (a *App) Choose() (string, error) {
	opts := runtime.OpenDialogOptions{Title: "打开根目录"}
	if a.db != nil {
		var root string
		if a.db.QueryRow("SELECT value FROM settings WHERE key='root'").Scan(&root) == nil {
			if dir, err := directory(root); err == nil {
				opts.DefaultDirectory = dir
			}
		}
	}
	return runtime.OpenDirectoryDialog(a.ctx, opts)
}

func (a *App) Copy(text string) error {
	a.clipboardMu.Lock()
	defer a.clipboardMu.Unlock()
	return copyClipboardText(text)
}

func (a *App) Paste(folder string) (ImportResult, error) {
	out := ImportResult{Paths: []string{}, Errors: []string{}}
	dir, err := directory(folder)
	if err != nil {
		return out, err
	}
	paths, img, err := a.readClipboard()
	if err != nil {
		return out, err
	}
	if len(paths) > 0 {
		return a.Import(dir, paths)
	}
	path, err := saveClipboardImage(dir, img)
	if err != nil {
		return out, err
	}
	out.Paths = append(out.Paths, path)
	return out, nil
}
