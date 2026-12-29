// Package ui is the Gio renderer and input dispatcher for the editor. All
// implementation files carry the "gui" build tag so that headless builds
// (the CLI, CI without graphics headers) never import Gio. Nothing in this
// package imports gioui.org/app: the window is owned by cmd/fotopress-gui, so
// the widget and layout code compiles and is tested without any platform
// headers.
package ui
