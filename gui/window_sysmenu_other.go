//go:build !windows

package gui

import "github.com/egoist/mygo"

func installDesktopKeyFilter(*mygo.Window) {}

func applyDesktopKeymap(*mygo.Window, desktopKeymap) {}
