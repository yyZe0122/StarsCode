package main

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openTurnIPC(ctx context.Context, connection *coreConnection, command string) (*coreclient.Client, error) {
	optional := []string{localipc.GroupProfiles}
	if command == "tui" {
		optional = append(optional, localipc.GroupWorkflows)
	}
	var redial coreclient.Redial
	if command == "tui" && connection.dialAgain != nil {
		optional = append(optional, localipc.GroupInspection)
		redial = connection.dialAgain
	} else if connection.dialAgain != nil {
		redial = connection.redial
	}
	return coreclient.Open(ctx, connection.conn, coreclient.Handshake{
		Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: optional,
		NegotiateHandoff:   true,
		NegotiateToolCalls: true,
	}, redial)
}
