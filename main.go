package main

import (
	"log"
	"os"

	"mygo-music/internal/app"
)

func main() {
	// A coding agent starts the app as `<app> mcp`, to use it over MCP.
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := app.ServeMCP(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
