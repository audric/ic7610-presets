#!/bin/sh
# Builds the Linux program and the Windows .exe into this folder.
set -e
cd "$(dirname "$0")"
go vet ./...
go build -trimpath -ldflags "-s -w" -o ic7610 .
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o ic7610.exe .
ls -l ic7610 ic7610.exe
