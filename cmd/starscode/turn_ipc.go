package main

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openTurnIPC(ctx context.Context, connection *coreConnection) (*coreclient.Client, error) {
	var redial coreclient.Redial
	if connection.dialAgain != nil {
		redial = connection.redial
	}
	return coreclient.Open(ctx, connection.conn, coreclient.Handshake{
		MaxMinor: 7, MinMinor: 6,
		Capabilities:         []string{"tree", localipc.TurnSelection, localipc.TurnRules, localipc.HumanInteractions, localipc.LatestRoot},
		OptionalCapabilities: []string{localipc.OfficialLocalAuth, localipc.ProfileModelCandidates},
	}, redial)
}
