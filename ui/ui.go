// Package ui has the wallet's page, as build.py makes it in the folder dist: the scripts from src, translated to
// JavaScript, the fonts, and the other files of this folder.
package ui

import (
	"embed"
	"io/fs"
)

//go:embed dist
var files embed.FS

// Page is the page's files.
func Page() fs.FS {
	page, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err) // the name is right
	}
	return page
}
