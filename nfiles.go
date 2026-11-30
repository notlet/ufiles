package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed browser.html
var browserTemplateHTML string

var browserTemplate *template.Template
var rootfs http.Dir

type Browser struct {
	Path    string
	Error   string
	Entries []Entry
	Len     int
}

type Entry struct {
	Name  string    `json:"name"`
	Size  string    `json:"size"`
	Mode  EntryMode `json:"mode"`
	MTime string    `json:"mtime"`
}

type EntryMode struct {
	Dir  bool `json:"d"`
	Link bool `json:"l"`
}

func either(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}

func displayName(e Entry) string {
	if e.Mode.Dir {
		return "/" + e.Name
	}
	return e.Name
}

func displaySize(e Entry) string {
	if !e.Mode.Dir {
		return e.Size
	}

	return ""
}

func formatEntryTable(entries []Entry) []string {
	widthName := 0
	widthSize := 0
	widthTime := 0

	for _, e := range entries {
		name := displayName(e)

		if len(name) > widthName {
			widthName = len(name)
		}
		if len(e.Size) > widthSize {
			widthSize = len(e.Size)
		}
		if len(e.MTime) > widthTime {
			widthTime = len(e.MTime)
		}
	}

	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = fmt.Sprintf(
			"%s  %s  %s",
			rPad(displayName(e), widthName, " "),
			rPad(displaySize(e), widthSize, " "),
			rPad(e.MTime, widthTime, " "),
		)
	}

	return out
}

func rPad(s string, l int, ch string) string {
	out := (s + strings.Repeat(ch, l))
	return out[:l]
}

func byteSize(b int64) string {
	bf := float64(b)

	for _, unit := range []string{"", " k", " M", " G", " T"} {
		if math.Abs(bf) < 1000.0 {
			return fmt.Sprintf("%s%sB", strconv.FormatFloat(math.Round(bf*10)/10, 'f', -1, 64), unit)
		}
		bf /= 1000.0
	}

	return fmt.Sprintf("%.1fPB", bf)
}

func getMode(f fs.FileInfo) EntryMode {
	return EntryMode{
		Dir:  f.Mode().IsDir(),
		Link: f.Mode()&fs.ModeSymlink != 0,
	}
}

func serve(w http.ResponseWriter, r *http.Request) {
	upath := r.URL.Path
	if !strings.HasPrefix(upath, "/") {
		upath = "/" + upath
	}

	isHTML := strings.Contains(r.Header.Get("Accept"), "text/html")
	isJSON := strings.Contains(r.Header.Get("Accept"), "application/json")

	e := func(message string, code int) {
		if isHTML {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(code)

			browserTemplate.Execute(w, Browser{
				Path:  upath,
				Error: message,
			})
		} else {
			http.Error(w, message, code)
		}
	}

	f, err := rootfs.Open(upath)
	if err != nil {
		if os.IsNotExist(err) {
			e("path does not exist", http.StatusNotFound)
			return
		} else {
			e("forbidden", http.StatusForbidden)
			return
		}
	}
	defer f.Close()

	s, err := f.Stat()
	if err != nil {
		e("error reading location", http.StatusInternalServerError)
		return
	}

	if s.IsDir() {
		fsentries, err := f.Readdir(-1)
		if err != nil {
			e("error reading directory", http.StatusInternalServerError)
		}

		sort.Slice(fsentries, func(a, b int) bool {
			if fsentries[a].IsDir() && !fsentries[b].IsDir() {
				return true
			}
			if !fsentries[a].IsDir() && fsentries[b].IsDir() {
				return false
			}

			return fsentries[a].Name() < fsentries[b].Name()
		})

		entries := make([]Entry, len(fsentries))
		for i, e := range fsentries {
			s := func() fs.FileInfo {
				if e.Mode()&fs.ModeSymlink != 0 {
					ePath := path.Join(upath, e.Name())
					child, err := rootfs.Open(ePath)
					if err != nil {
						return e
					}

					stat, err := child.Stat()
					if err != nil {
						return e
					}

					child.Close()

					return stat
				}

				return e
			}()

			entries[i] = Entry{
				Name:  s.Name(),
				Size:  byteSize(s.Size()),
				Mode:  getMode(s),
				MTime: s.ModTime().Format("02/01/2006 15:04:05"),
			}
		}

		if isHTML {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")

			browserTemplate.Execute(w, Browser{
				Path:    upath,
				Entries: entries,
				Len:     len(entries),
			})

			return
		} else if isJSON {
			out, err := json.Marshal(entries)
			if err != nil {
				e("failed marshalling json", http.StatusInternalServerError)
			}

			w.Header().Set("Content-Type", "application/json")
			w.Write(out)

			return
		} else {
			out := make([]string, len(entries)+2)

			var width int
			if len(entries) > 0 {
				entryTable := formatEntryTable(entries)
				for i, e := range entryTable {
					out[i+1] = fmt.Sprintf("┃ %s ┃", e)
				}

				width = len([]rune(out[1]))
			} else {
				width = len([]rune(upath)) + 5
			}

			header := fmt.Sprintf("┏━ %s ", upath)
			fill := width - len([]rune(header)) - 1

			if fill > 0 {
				header += strings.Repeat("━", fill) + "┓"
			} else if fill == 0 {
				header += "┓"
			}

			out[0] = header

			count := fmt.Sprintf("%d entries", len(entries))
			out[len(entries)+1] = fmt.Sprintf("┗%s %s ━┛", strings.Repeat("━", width-len(count)-5), count)

			for _, l := range out {
				fmt.Fprintln(w, l)
			}

		}
	} else {
		serveFile(w, r, f, s)
	}

	//fmt.Fprintf(w, "the path is %s, accepts html: %v", upath, isHTML)
}

func serveFile(w http.ResponseWriter, r *http.Request, f http.File, s os.FileInfo) {
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", s.Name()))
	w.Header().Set("Last-Modified", s.ModTime().UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Type", either(mime.TypeByExtension(filepath.Ext(s.Name())), "application/octet-stream"))

	http.ServeContent(w, r, s.Name(), s.ModTime(), f)
}

func main() {
	addr := flag.String("a", "0.0.0.0", "address to bind to")
	port := flag.String("p", "3000", "port to run webserver on")
	tmpl := flag.String("template", "", "use custom browser.html template")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [options] dirname\n", os.Args[0])
		flag.PrintDefaults()
	}

	flag.Parse()

	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}

	dir := flag.Arg(0)
	root, err := filepath.Abs(dir)
	if err != nil {
		log.Fatalf("invalid root path: %v", err)
	}

	stat, err := os.Stat(dir)
	if err != nil && os.IsNotExist(err) {
		log.Fatalf("invalid root path: %v", err)
	}

	if !stat.IsDir() {
		log.Fatalf("not a directory: %s", root)
	}

	var browserFuncs = template.FuncMap{}

	if *tmpl != "" {
		templatePath, err := filepath.Abs(*tmpl)
		if err != nil {
			log.Fatalf("invalid template path: %v", err)
		}

		loaded, err := template.New("browse").Funcs(browserFuncs).ParseFiles(templatePath)
		if err != nil {
			log.Fatalf("unable to load custom browser template: %v", err)
		}

		browserTemplate = loaded
	} else {
		loaded, err := template.New("browse").Funcs(browserFuncs).Parse(browserTemplateHTML)
		if err != nil {
			log.Fatalf("unable to load embedded browser template: %v", err)
		}

		browserTemplate = loaded
	}

	rootfs = http.Dir(root)
	log.Printf("serving %s", rootfs)

	server := &http.Server{Addr: fmt.Sprintf("%s:%s", *addr, *port), Handler: http.HandlerFunc(serve)}
	log.Printf("started server at http://%s", server.Addr)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR2)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server closed: %v", err)
		}
	case <-ctx.Done():
		log.Printf("received %s", ctx.Err())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := server.Shutdown(ctx); err != nil {
			log.Fatalf("failed shutting down the server: %v", err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}

		log.Print("shut down normally, have a good day")
	}
}
