// This is the helper that connects to an app from inside its container, for
// agents that run on a Mac. On Linux, cfab itself does that: see "cfab relay".
package main

import (
	"context"
	"os"
	"strconv"

	"compufab/internal/tunnel"
)

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return os.Stdin.Close() }

func main() {
	if len(os.Args) == 3 && os.Args[1] == "relay" {
		if port, err := strconv.Atoi(os.Args[2]); err == nil {
			tunnel.Relay(context.Background(), stdio{}, port)
			return
		}
	}
	os.Stderr.WriteString("this is for the agent only\n")
	os.Exit(1)
}
