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

var conf = struct {
	Root     string
	Address  string
	Port     string
	Template string
	Browse   bool
	TopLevel bool
	NoJS     bool
}{
	Address:  "0.0.0.0",
	Port:     "3333",
	Browse:   true,
	TopLevel: true,
	NoJS:     false,
}

type BrowserConf struct {
	BodyOnly bool
	NoJS     bool
}

type Browser struct {
	Path    string
	Error   string
	Entries []Entry
	Len     int
	Conf    BrowserConf
}

type Entry struct {
	Name  string    `json:"name"`
	Size  string    `json:"size"`
	Mode  EntryMode `json:"mode"`
	MTime string    `json:"mtime"`
}

type EntryMode struct {
	Dir bool `json:"d"`
}

func either(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}

func envbool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		return v == "1" || strings.ToLower(v) == "true"
	}

	return def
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
		Dir: f.Mode().IsDir(),
	}
}

func serve(w http.ResponseWriter, r *http.Request) {
	upath := r.URL.Path
	if !strings.HasPrefix(upath, "/") {
		upath = "/" + upath
	}

	dpath := upath

	if !conf.TopLevel {
		parts := strings.SplitN(upath, "/", 3)
		if len(parts) <= 2 {
			http.Error(w, "top level paths are not allowed", http.StatusBadRequest)
			return
		}

		dpath = "/" + parts[2]
	}

	isHTML := strings.Contains(r.Header.Get("Accept"), "text/html")
	isJSON := strings.Contains(r.Header.Get("Accept"), "application/json")

	bconf := BrowserConf{
		BodyOnly: strings.Contains(r.Header.Get("Accept"), "bodyOnly"),
		NoJS:     conf.NoJS,
	}

	e := func(message string, code int) {
		if isHTML {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(code)

			browserTemplate.Execute(w, Browser{
				Path:  dpath,
				Error: message,
				Conf:  bconf,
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
		if conf.Browse == false {
			e("path does not exist", http.StatusNotFound)
			return
		}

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
				Path:    dpath,
				Entries: entries,
				Len:     len(entries),
				Conf:    bconf,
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

			width := func() int {
				if len(entries) > 0 {
					entryTable := formatEntryTable(entries)
					for i, e := range entryTable {
						out[i+1] = fmt.Sprintf("┃  %s  ┃", e)
					}

					return len([]rune(out[1]))
				} else {
					return len([]rune(dpath)) + 5
				}
			}()

			header := fmt.Sprintf("┏━ %s ", dpath)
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
}

func serveFile(w http.ResponseWriter, r *http.Request, f http.File, s os.FileInfo) {
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", s.Name()))
	w.Header().Set("Last-Modified", s.ModTime().UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Type", either(mime.TypeByExtension(filepath.Ext(s.Name())), "application/octet-stream"))

	http.ServeContent(w, r, s.Name(), s.ModTime(), f)
}

func main() {
	addrArg := flag.String("a", "0.0.0.0", "address to bind to")
	portArg := flag.String("p", "3333", "port to run webserver on")
	tmplArg := flag.String("t", "", "use custom browser.html template")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [options] dirname\n", os.Args[0])
		flag.PrintDefaults()
	}

	flag.Parse()

	if flag.NArg() != 1 && os.Getenv("UFILES_ROOT") == "" {
		flag.Usage()
		os.Exit(2)
	}

	dir := either(flag.Arg(0), os.Getenv("UFILES_ROOT"))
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

	conf.Root = root
	conf.Address = either(*addrArg, os.Getenv("UFILES_ADDRESS"), conf.Address)
	conf.Port = either(*portArg, os.Getenv("UFILES_PORT"), conf.Port)
	conf.Template = either(*tmplArg, os.Getenv("UFILES_TEMPLATE"))
	conf.Browse = envbool("UFILES_BROWSE", conf.Browse)
	conf.TopLevel = envbool("UFILES_TOPLEVEL", conf.TopLevel)
	conf.NoJS = envbool("UFILES_NOJS", conf.NoJS)

	var browserFuncs = template.FuncMap{}

	if conf.Template != "" {
		templatePath, err := filepath.Abs(conf.Template)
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

	rootfs = http.Dir(conf.Root)
	log.Printf("serving %s", rootfs)

	server := &http.Server{Addr: fmt.Sprintf("%s:%s", conf.Address, conf.Port), Handler: http.HandlerFunc(serve)}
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
