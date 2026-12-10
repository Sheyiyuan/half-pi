package main

import (
	"context"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func configureRemoteArtifacts(authority *remoteexec.Authority, service *artifact.Service) {
	authority.SetArtifactService(func(ctx context.Context, run remoteexec.Run, request tools.PublishFileRequest, validate func() bool) (string, int64, func(), error) {
		principal := run.Metadata.PrincipalID
		if principal == "" {
			principal = artifact.LocalPrincipalID
		}
		ticket, err := service.Issue(ctx, artifact.Binding{
			ConversationID: run.SessionID, RequestID: run.Metadata.RequestID, PrincipalID: principal,
			HandID: run.HandID, SessionID: run.ConnectionID, RunID: run.ID,
			Path: request.Path, Title: request.Title, DisplayName: request.DisplayName, Validate: validate,
		})
		if err != nil {
			return "", 0, nil, err
		}
		return ticket.Token, ticket.MaxBytes, func() { service.Revoke(ticket.Token) }, nil
	}, func(ctx context.Context, id string) (protocol.ArtifactRef, error) {
		record, err := service.Get(ctx, id)
		return record.Ref(), err
	})
	authority.SetArtifactDownloadIssuer(func(ctx context.Context, run remoteexec.Run, artifactID string, validate func() bool) (string, int64, func(), error) {
		principal := run.Metadata.PrincipalID
		if principal == "" {
			principal = artifact.LocalPrincipalID
		}
		ticket, err := service.IssueDownload(ctx, artifact.DownloadBinding{
			ArtifactID: artifactID, ConversationID: run.SessionID, PrincipalID: principal,
			HandID: run.HandID, SessionID: run.ConnectionID, RunID: run.ID, Validate: validate,
		})
		if err != nil {
			return "", 0, nil, err
		}
		return ticket.Token, ticket.MaxBytes, func() { service.RevokeDownload(ticket.Token) }, nil
	})
}
