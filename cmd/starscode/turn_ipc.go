package main

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openTurnIPC(ctx context.Context, connection *coreConnection, command string) (*coreclient.Client, error) {
	var redial coreclient.Redial
	if connection.dialAgain != nil {
		redial = connection.redial
	}
	optional := []string{localipc.OfficialLocalAuth, localipc.ProfileModelCandidates}
	if command == "run" {
		optional = append(optional, localipc.TurnHandoff, localipc.RootHistory, localipc.TaskHistory, localipc.SharedContext)
	}
	return coreclient.Open(ctx, connection.conn, coreclient.Handshake{
		MaxMinor: 7, MinMinor: 6,
		Capabilities:         []string{"tree", localipc.TurnSelection, localipc.TurnRules, localipc.HumanInteractions, localipc.LatestRoot},
		OptionalCapabilities: optional,
	}, redial)
}
