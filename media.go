package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	thumbVersion  = "v3-"
	previewEdge   = 4096
	thumbBudget   = 512 << 20
	thumbMaxFiles = 12000
)

func thumbnailEdge(value string) int {
	switch value {
	case "768":
		return 768
	case "1024":
		return 1024
	default:
		return 512
	}
}

var mediaTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".jpe": "image/jpeg", ".jfif": "image/jpeg", ".apng": "image/apng",
	".gif": "image/gif", ".bmp": "image/bmp", ".webp": "image/webp",
	".tif": "image/tiff", ".tiff": "image/tiff",
	".svg": "image/svg+xml", ".ico": "image/x-icon",
}

func validMediaID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func (a *App) serveMedia(w http.ResponseWriter, r *http.Request) {
	route, id, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/") || !ok || (route != "thumb" && route != "preview") || !validMediaID(id) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	// WebViews may omit fetch metadata. Keep the sandbox even for image requests.
	dest := r.Header.Get("Sec-Fetch-Dest")
	if r.Header.Get("Sec-Fetch-Mode") == "navigate" || (dest != "" && dest != "image" && dest != "empty") {
		http.Error(w, "Image requests only", http.StatusForbidden)
		return
	}
	path := a.mediaPath(id)
	typ := mediaTypes[strings.ToLower(filepath.Ext(path))]
	if path == "" || typ == "" {
		http.NotFound(w, r)
		return
	}
	edge, key := previewEdge, r.URL.Path
	if route == "thumb" {
		edge = thumbnailEdge(r.URL.Query().Get("edge"))
		key = thumbVersion + strconv.Itoa(edge) + "-" + id
		h.Set("ETag", `"`+key+`"`)
	} else {
		h.Set("ETag", `"v2-`+key+`"`)
	}
	// SVG and ICO are rendered by the browser, never parsed by a Go decoder.
	if (route == "preview" && typ != "image/tiff") || typ == "image/svg+xml" || typ == "image/x-icon" {
		if !serveMediaFile(w, r, path, typ) {
			http.NotFound(w, r)
		}
		return
	}
	cache := ""
	if route == "thumb" {
		if dir := thumbDirectory(); dir != "" {
			cache = filepath.Join(dir, key+".png")
			if serveMediaFile(w, r, cache, "image/png") {
				return
			}
		}
	}
	data, err := loadMediaPNG(r.Context(), key, path, cache, edge)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
		} else if r.Context().Err() == nil {
			http.Error(w, "Image unavailable", http.StatusUnprocessableEntity)
		}
		return
	}
	serveMediaContent(w, r, "image/png", bytes.NewReader(data))
}

func serveMediaFile(w http.ResponseWriter, r *http.Request, path, typ string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	serveMediaContent(w, r, typ, f)
	return true
}

func serveMediaContent(w http.ResponseWriter, r *http.Request, typ string, src io.ReadSeeker) {
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	http.ServeContent(w, r, "", time.Time{}, src)
}

type thumbJob struct {
	done chan struct{}
	data []byte
	err  error
}

var (
	thumbSlots     = make(chan struct{}, min(2, runtime.GOMAXPROCS(0)))
	thumbJobs      sync.Map
	thumbDirectory = sync.OnceValue(func() string {
		base, err := os.UserCacheDir()
		if err != nil || !filepath.IsAbs(base) {
			return ""
		}
		dir := filepath.Join(base, "LocalSnap", "thumbs")
		if os.MkdirAll(dir, 0700) != nil {
			return ""
		}
		scheduleThumbTrim(dir)
		return dir
	})
)

func loadMediaPNG(ctx context.Context, key, path, cache string, edge int) ([]byte, error) {
	for {
		job := &thumbJob{done: make(chan struct{})}
		if value, loaded := thumbJobs.LoadOrStore(key, job); loaded {
			active := value.(*thumbJob)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-active.done:
				if active.err == context.Canceled || active.err == context.DeadlineExceeded {
					continue
				}
				return active.data, active.err
			}
		}
		defer close(job.done)
		defer thumbJobs.Delete(key)
		select {
		case <-ctx.Done():
			job.err = ctx.Err()
		case thumbSlots <- struct{}{}:
			defer func() { <-thumbSlots }()
			if job.err = ctx.Err(); job.err == nil {
				job.data, job.err = decodeMediaPNG(path, edge)
				if job.err == nil && cache != "" {
					storeThumbnail(cache, job.data)
				}
			}
		}
		return job.data, job.err
	}
}

func decodeMediaPNG(path string, maxEdge int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return nil, errors.New("invalid image source")
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, err
	}
	w, h := cfg.Width, cfg.Height
	if w <= 0 || h <= 0 || max(w, h) > 32768 || w*h > 32_000_000 {
		return nil, errors.New("invalid image dimensions")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h = b.Dx(), b.Dy()
	if edge := max(w, h); edge > maxEdge {
		dst := image.NewRGBA(image.Rect(0, 0, max(1, w*maxEdge/edge), max(1, h*maxEdge/edge)))
		if maxEdge == previewEdge {
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		} else {
			// Bound the cubic filter's work and scratch space on large sources.
			if limit := 2 * maxEdge; edge > limit {
				mid := image.NewRGBA(image.Rect(0, 0, max(1, w*limit/edge), max(1, h*limit/edge)))
				draw.ApproxBiLinear.Scale(mid, mid.Bounds(), src, b, draw.Src, nil)
				src = mid
			}
			draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		}
		src = dst
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	err = enc.Encode(&buf, src)
	return buf.Bytes(), err
}

func storeThumbnail(path string, data []byte) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".thumb-*")
	if err != nil {
		return
	}
	_, err = f.Write(data)
	if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
		os.Remove(f.Name())
		return
	}
	scheduleThumbTrim(dir)
}

var thumbTrim struct {
	sync.Mutex
	running bool
	writes  int
}

// Trim oldest entries in batches, keeping cache hits read-only.
func scheduleThumbTrim(dir string) {
	thumbTrim.Lock()
	defer thumbTrim.Unlock()
	thumbTrim.writes++
	if thumbTrim.running || thumbTrim.writes%128 != 1 {
		return
	}
	thumbTrim.running = true
	go func() {
		defer func() {
			thumbTrim.Lock()
			thumbTrim.running = false
			thumbTrim.Unlock()
		}()
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var files []os.FileInfo
		var total int64
		for _, entry := range entries {
			name, ok := strings.CutSuffix(entry.Name(), ".png")
			if !ok {
				continue
			}
			id, legacy := strings.CutPrefix(name, "v1-")
			if !legacy {
				rest, current := strings.CutPrefix(name, thumbVersion)
				size, suffix, found := strings.Cut(rest, "-")
				if !current || !found || size != strconv.Itoa(thumbnailEdge(size)) {
					continue
				}
				id = suffix
			}
			if !validMediaID(id) {
				continue
			}
			if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
				files = append(files, info)
				total += info.Size()
			}
		}
		if total <= thumbBudget && len(files) <= thumbMaxFiles {
			return
		}
		sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
		count := len(files)
		for _, info := range files {
			if total <= thumbBudget*9/10 && count <= thumbMaxFiles*9/10 {
				break
			}
			if os.Remove(filepath.Join(dir, info.Name())) == nil {
				total -= info.Size()
				count--
			}
		}
	}()
}
