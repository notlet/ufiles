FROM golang:1.27.4-alpine AS builder

WORKDIR /build

COPY ufiles.go browser.html ./
RUN go build -o ufiles ufiles.go

RUN mkdir /empty

FROM scratch AS final

COPY --from=builder /build/ufiles /ufiles
COPY --from=builder --chown=63333:63333 /empty /files

LABEL org.opencontainers.image.source=https://github.com/notlet/ufiles
LABEL org.opencontainers.image.description="extremely lightweight universal file server written in go"
LABEL org.opencontainers.image.licenses=MIT
LABEL org.opencontainers.image.authors="notlet"

VOLUME /files
EXPOSE 3333

USER 63333:63333

ENTRYPOINT ["/ufiles"]
CMD ["/files"]
