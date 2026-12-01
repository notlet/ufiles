# μfiles
extremely lightweight universal file server written in Go

---
using it is as simple as
```bash
ufiles /path/to/directory
```

or with command line arguments
```bash
ufiles -a 127.0.0.1 -p 3333 /path/to/directory
```

### environment
configuration is possible though environment variables.
- **UFILES_ROOT** the root directory to use, CLI argument takes priority
- **UFILES_ADDRESS** default `0.0.0.0`, address to bind to, CLI argument takes priority
- **UFILES_PORT** default `3333`, port to use, CLI argument takes priority
- **UFILES_BROWSE** default `true`, enable browsing directories
- **UFILES_TEMPLATE** use custom `browser.html` template
- **UFILES_TOPLEVEL** default `true`, see toplevel mode section
- **UFILES_NOJS** disable `browser.html` JS navigation prefetcher

###  toplevel mode
when enabled (default), browse `root` directory as a normal filesystem. when disabled, top level directories are treated as separate roots, allowing using one μfiles instance for hosting multiple services by rewriting paths with reverse proxies. 

for example: 
- set up `/files` root directory
- create `/files/movies` and `/files/shares` and disable toplevel mode
- set up reverse proxy to point `movies.example.com` to `localhost:3333`, rewriting path to add a `/movies` prefix, and also set up `shares.example.com` to same address, but rewriting path to add a `/shares` prefix instead
- one μfiles instance now serves both domains, neither of which link to eachother

### docker
see `compose.yaml` for an example.