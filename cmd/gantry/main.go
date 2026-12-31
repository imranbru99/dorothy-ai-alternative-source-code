// Command gantry is the runner for the machines of a team.
package main

import (
	"fmt"
	"os"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/cli"
)

func main() {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(cli.Main(os.Args[1:], []string{self, "hold"}, os.Stdout))
}
