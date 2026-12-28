package main

import (
	"log"

	vpnwindows "github.com/honorens/tunvi/internal/vpn/windows"
)

func main() {
	if err := vpnwindows.RunService(); err != nil {
		log.Fatal(err)
	}
}
