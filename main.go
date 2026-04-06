package main

import (
	"context"
	"os"

	"github.com/InvestNetwork/investnet-go-sdk/app"

	"github.com/InvestNetwork/investnet-dvpnhealthx/cmd"
)

func main() {
	exitCode := app.Run(context.Background(), cmd.NewRootCmd)
	os.Exit(exitCode)
}
