package main

import (
	"escrow-service/internal/config"
	"fmt"
)

func main() {
	config := config.MustLoad()
	fmt.Printf("%+v\n", config)
}