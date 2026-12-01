ARG DEBIAN_RELEASE=bookworm
FROM golang:1.27.4-bookworm AS toolchain

FROM debian:${DEBIAN_RELEASE}-slim
COPY --from=toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"
ENV GOPATH=/go

WORKDIR /app

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates gcc libc6-dev gcc-mingw-w64-x86-64 git && \
    rm -rf /var/lib/apt/lists/*

CMD ["/bin/sh"]

