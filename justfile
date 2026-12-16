image := "moby-py"
platform := "linux/amd64"
label := "moby.rootfs-export"
rootfs := "rootfs.tar.gz"

# Build the rootfs and the Go binary
default: build

# Build the Go binary (linux/amd64) with the rootfs embedded
build: rootfs
    GOOS=linux GOARCH=amd64 go build -o moby .

# Build the Docker image, export its filesystem to rootfs.tar.gz, then clean up
rootfs:
    #!/usr/bin/env bash
    set -euo pipefail

    cid=""
    cleanup() {
        if [ -n "$cid" ]; then docker rm -f "$cid" >/dev/null || true; fi
        docker rmi -f {{ image }} >/dev/null 2>&1 || true
        rm -f {{ rootfs }}.tmp
    }
    trap cleanup EXIT

    docker build -t {{ image }} --platform {{ platform }} src
    cid=$(docker create --platform {{ platform }} --label {{ label }} {{ image }})

    # Write to a temp file first so a failed export never leaves a partial rootfs
    docker export "$cid" | gzip > {{ rootfs }}.tmp
    mv {{ rootfs }}.tmp {{ rootfs }}
    echo "Wrote {{ rootfs }}"

    # Export done: remove the container and image now
    docker rm -f "$cid" >/dev/null
    cid=""
    docker rmi -f {{ image }} >/dev/null
    echo "Removed export container and {{ image }} image"

# Remove the built binary, plus any export containers or image left behind
clean:
    rm -f moby
