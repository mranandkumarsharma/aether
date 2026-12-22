package main

import (
	"context"
	"errors"
	"fmt"

	"aether/internal/api"
)

// runTelegram pairs the owner's phone with their Telegram bot, says whether
// it is paired, or unpairs it.
func runTelegram(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: aether telegram pair | status | unpair")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch args[0] {
	case "pair":
		var p api.TelegramPairing
		if err := c.do(ctx, "POST", "/v1/telegram/pair", nil, &p); err != nil {
			return err
		}
		fmt.Println(p.Message)
		fmt.Println("Approvals then come to that chat as a short line with Approve and Deny. Sending mail, deleting,")
		fmt.Println("commands, web requests and MCP tools are answered on the page only.")
		return nil
	case "status":
		var s api.TelegramStatus
		if err := c.do(ctx, "GET", "/v1/telegram", nil, &s); err != nil {
			return err
		}
		switch {
		case !s.Ready:
			fmt.Println("Not set up:", s.Hint)
		case s.Paired:
			fmt.Println("Paired: approvals go to your chat with @" + s.Bot + ".")
		default:
			fmt.Println("Ready, not paired: run aether telegram pair.")
		}
		return nil
	case "unpair":
		if err := c.do(ctx, "DELETE", "/v1/telegram", nil, nil); err != nil {
			return err
		}
		fmt.Println("Unpaired: nothing more goes to Telegram.")
		return nil
	}
	return errors.New("usage: aether telegram pair | status | unpair")
}
