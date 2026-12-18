package main

import (
	"fmt"
	"log"
	"os"

	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/server"
	"github.com/fasteda/drive/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("Fasteda Drive " + version.String())
		return
	}
	cfg := config.Load()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "doctor":
			app, err := server.New(cfg)
			if err != nil {
				log.Fatal(err)
			}
			defer app.Close()
			if err := app.Doctor(); err != nil {
				os.Exit(1)
			}
			return
		case "serve", "run":
			// fallthrough
		default:
			fmt.Fprintf(os.Stderr, "usage: %s [serve|doctor|version]\n", os.Args[0])
			os.Exit(2)
		}
	}
	log.Printf("Fasteda Drive %s", version.String())
	app, err := server.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	log.Fatal(app.Run())
}
