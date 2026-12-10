#!/bin/sh
# Builds the Linux program (static, runs on any x86-64 distribution) and the
# Windows .exe into this folder.
set -e
cd "$(dirname "$0")"
go vet ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ic7610 .
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o ic7610.exe .
ls -l ic7610 ic7610.exe
