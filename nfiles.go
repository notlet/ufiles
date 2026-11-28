package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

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

func main() {
	addr := flag.String("a", "0.0.0.0", "address to bind to")
	port := flag.String("p", "3000", "port to run webserver on")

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

	log.Printf("serving %s", root)

	server := &http.Server{Addr: fmt.Sprintf("%s:%s", *addr, *port)}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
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
