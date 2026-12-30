package main

import (
	"fmt"
	"os"

	"simulsys/internal/deploy"
)

func main() {
	if err := deploy.Run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "simulsys-deploy:", err)
		os.Exit(1)
	}
}
