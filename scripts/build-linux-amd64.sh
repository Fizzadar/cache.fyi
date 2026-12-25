#!/bin/sh

set -euxo pipefail

GOARCH=amd64 GOOS=linux CGO_ENABLED=0 go build -o ./dist/cachefyi-linux-amd64 ./cmd/cachefyi

scp -P 1022 ./dist/cachefyi-linux-amd64 cache.fizzadar.com:
