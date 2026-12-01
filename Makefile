build:
	go build -o ufiles ufiles.go

build-docker:
	docker build \
		--platform linux/amd64 \
		--tag ghcr.io/notlet/ufiles:latest .
