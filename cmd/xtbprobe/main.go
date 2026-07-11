// Command xtbprobe validates demo CoreAPI authentication without requesting
// account data or exposing trading methods.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/bociortdinu/trading_hands/config"
	"github.com/bociortdinu/trading_hands/xstation"
)

func main() {
	account := os.Getenv("XTB_ACCOUNT_NUMBER")
	tgt, err := config.ReadTGT()
	if err != nil {
		fail(err)
	}
	client, err := xstation.NewClient(xstation.Config{
		URL: xstation.DemoURL, AccountNumber: account, TGT: tgt,
		TradingEnabled: false, RequestTimeout: 15 * time.Second,
	})
	if err != nil {
		fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		fail(err)
	}
	defer client.Close()
	fmt.Println("SUCCESS: demo CoreAPI authentication completed; no account-data or trading command was sent")
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "FAILED:", err)
	os.Exit(1)
}
