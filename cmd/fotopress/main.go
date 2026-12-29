// Command fotopress builds photobooks and calendars and orders them from print providers.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/shaoyanji/fotopress/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], cli.Env{})
	stop()
	os.Exit(code)
}
