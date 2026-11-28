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
	"net/http"
	"os"
	"os/signal"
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
		Link: !f.Mode().IsRegular(),
	}
}

func Serve(w http.ResponseWriter, r *http.Request) {
	upath := r.URL.Path
	if !strings.HasPrefix(upath, "/") {
		upath = "/" + upath
	}

	isHTML := strings.Contains(r.Header.Get("Accept"), "text/html")
	isJSON := strings.Contains(r.Header.Get("Accept"), "application/json")

	f, err := rootfs.Open(upath)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "path does not exist", http.StatusNotFound)
			return
		} else {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	defer f.Close()

	s, err := f.Stat()
	if err != nil {
		http.Error(w, "error reading location", http.StatusInternalServerError)
		return
	}

	if s.IsDir() {
		fsentries, err := f.Readdir(-1)
		if err != nil {
			http.Error(w, "error reading directory", http.StatusInternalServerError)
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
			entries[i] = Entry{
				Name:  e.Name(),
				Size:  byteSize(e.Size()),
				Mode:  getMode(e),
				MTime: e.ModTime().Format("02/01/2006 15:04:05"),
			}
		}

		if isHTML {
			browserTemplate.Execute(w, Browser{
				Path:    upath,
				Entries: entries,
				Len:     len(entries),
			})
		} else if isJSON {
			out, err := json.Marshal(entries)
			if err != nil {
				http.Error(w, "failed marshalling json", http.StatusInternalServerError)
			}

			w.Header().Set("Content-Type", "application/json")
			w.Write(out)
			return
		}
	}

	if isHTML {
		browserTemplate.Execute(w, "test")
	} else {
		fmt.Fprintf(w, "the path is %s, accepts html: %v", upath, isHTML)
	}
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

	server := &http.Server{Addr: fmt.Sprintf("%s:%s", *addr, *port), Handler: http.HandlerFunc(Serve)}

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
