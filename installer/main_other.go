//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("OrbitalSetup is a Windows installer. Build with GOOS=windows (see build.sh).")
}
