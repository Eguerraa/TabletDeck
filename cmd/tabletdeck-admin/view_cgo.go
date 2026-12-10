//go:build !windows

package main

import webview "github.com/webview/webview_go"

func newView(title string, width, height int) view {
	w := webview.New(false)
	w.SetTitle(title)
	w.SetSize(width, height, webview.HintNone)
	return w
}
