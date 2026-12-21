//go:build unit

package service

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type siwcSlowRefreshClient struct {
	OpenAIOAuthClient
	started       chan struct{}
	release       chan struct{}
	refreshCtxErr error
}

func (c *siwcSlowRefreshClient) SIWCToken(ctx context.Context, form url.Values, _ string, _ string) (*openai.TokenResponse, *openai.SIWCIdentity, error) {
	close(c.started)
	<-c.release
	c.refreshCtxErr = ctx.Err()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return &openai.TokenResponse{AccessToken: "at-new", RefreshToken: "rt-new", ExpiresIn: 3600}, nil, nil
}

func TestSIWCRefreshSurvivesClientCancellation(t *testing.T) {
	repo := &siwcReauthRepo{host: "urn:uuid:h", ciphertext: encryptedSIWCGrant(t, siwcGrant{
		AccessToken: "at-old", RefreshToken: "rt-old", ClientID: "app_client", Subject: "sub",
		Email: "user@example.com", Scope: openai.SIWCScopes, ExpiresAt: time.Now().Unix(),
	})}
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"email": "user@example.com"}, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
	client := &siwcSlowRefreshClient{started: make(chan struct{}), release: make(chan struct{})}
	cfg := &config.Config{}
	cfg.Totp.EncryptionKeyConfigured = true
	svc := NewOpenAISIWCService(repo, &siwcReauthAccountRepo{account: account}, nil, client, siwcReauthEncryptor{}, cfg)

	requestCtx, cancelRequest := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var token string
	go func() {
		var err error
		token, err = svc.SIWCAccessToken(requestCtx, account, nil)
		done <- err
	}()
	<-client.started
	cancelRequest()
	close(client.release)

	require.NoError(t, <-done)
	require.NoError(t, client.refreshCtxErr)
	require.Equal(t, "at-new", token)
	require.True(t, strings.Contains(repo.ciphertext, `"refresh_token":"rt-new"`), repo.ciphertext)
}
