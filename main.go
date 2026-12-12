package main

import (
	"embed"

	"traffic-monitor/internal/monitor"
)

//go:embed LICENSE web/dist
var assets embed.FS

// Windows distributions can supply defaults via -ldflags -X.
var defaultDeviceID, defaultUploadURL string

func main() { monitor.Run(assets, defaultDeviceID, defaultUploadURL) }
