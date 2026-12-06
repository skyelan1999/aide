package main

import (
	"aide/internal/server"
	"log"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "run" {
		os.Exit(server.RunCLI(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 2 && os.Args[1] == "core" && os.Args[2] == "schema" {
		os.Exit(server.RunCoreSchemaCLI(os.Args[3:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "--knowledge-go-types" {
		if err := server.RunGoTypeHelper(os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := server.Run(); err != nil {
		log.Fatal(err)
	}
}
