package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html *.css favicon.svg *.js vendor/echarts
var files embed.FS

func Files() fs.FS {
	return files
}
