package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// SIWC sessions contain PKCE and a credential snapshot. Shared sessions must be
// encrypted, and consumption must never fall back to an independent local copy.
const siwcSessionPrefix = "oauth:session:openai:siwc:"

func siwcSessionStorageUnavailable() error {
	return infraerrors.ServiceUnavailable("OPENAI_SIWC_SESSION_STORAGE_UNAVAILABLE", "SIWC session storage unavailable. Restart authorization when storage recovers.")
}

func siwcSessionKey(id string) error {
	if len(id) != 32 {
		return errors.New("invalid SIWC session ID")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return errors.New("invalid SIWC session ID")
	}
	return nil
}

type siwcStoredSession struct {
	State                   string
	CodeVerifier            string
	ClientID                string
	ProxyURL                string
	RedirectURI             string
	CreatedAt               time.Time
	SIWCAccountID           int64
	SIWCNonce               string
	SIWCHostID              string
	SIWCPreviousGrant       string
	SIWCExpectedCredentials map[string]any
}

type siwcSessionEnvelope struct {
	ID      string
	Session *siwcStoredSession
}

func toSIWCStoredSession(s *openai.OAuthSession) *siwcStoredSession {
	return &siwcStoredSession{
		State: s.State, CodeVerifier: s.CodeVerifier, ClientID: s.ClientID, ProxyURL: s.ProxyURL,
		RedirectURI: s.RedirectURI, CreatedAt: s.CreatedAt, SIWCAccountID: s.SIWCAccountID, SIWCNonce: s.SIWCNonce,
		SIWCHostID: s.SIWCHostID, SIWCPreviousGrant: s.SIWCPreviousGrant, SIWCExpectedCredentials: s.SIWCExpectedCredentials,
	}
}

func (s *siwcStoredSession) toOAuthSession() *openai.OAuthSession {
	return &openai.OAuthSession{
		State: s.State, CodeVerifier: s.CodeVerifier, ClientID: s.ClientID, ProxyURL: s.ProxyURL,
		RedirectURI: s.RedirectURI, CreatedAt: s.CreatedAt, SIWCAccountID: s.SIWCAccountID, SIWCNonce: s.SIWCNonce,
		SIWCHostID: s.SIWCHostID, SIWCPreviousGrant: s.SIWCPreviousGrant, SIWCExpectedCredentials: s.SIWCExpectedCredentials,
	}
}

func (s *OpenAISIWCService) setSIWCSession(ctx context.Context, id string, session *openai.OAuthSession) error {
	if s.sharedSessions == nil {
		s.sessions.Set(id, session)
		return nil
	}
	if err := siwcSessionKey(id); err != nil {
		return err
	}
	raw, err := json.Marshal(siwcSessionEnvelope{ID: id, Session: toSIWCStoredSession(session)})
	if err != nil {
		return errors.New("failed to encode SIWC session")
	}
	ciphertext, err := s.encryptor.Encrypt(string(raw))
	if err != nil {
		return errors.New("failed to encrypt SIWC session")
	}
	sharedCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err = s.sharedSessions.Set(sharedCtx, id, ciphertext); err != nil {
		return siwcSessionStorageUnavailable()
	}
	return nil
}

func (s *OpenAISIWCService) readSIWCSession(ctx context.Context, id string, take bool) (*openai.OAuthSession, error) {
	if s.sharedSessions == nil {
		if take {
			session, _ := s.sessions.Take(id)
			return session, nil
		}
		session, _ := s.sessions.Get(id)
		return session, nil
	}
	if siwcSessionKey(id) != nil {
		return nil, nil
	}
	sharedCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var ciphertext string
	var ok bool
	var err error
	if take {
		ok, err = s.sharedSessions.Take(sharedCtx, id, &ciphertext)
	} else {
		ok, err = s.sharedSessions.Get(sharedCtx, id, &ciphertext)
	}
	if err != nil {
		return nil, siwcSessionStorageUnavailable()
	}
	if !ok {
		return nil, nil
	}
	plain, err := s.encryptor.Decrypt(ciphertext)
	if err != nil {
		return nil, nil
	}
	var envelope siwcSessionEnvelope
	if json.Unmarshal([]byte(plain), &envelope) != nil || envelope.ID != id || envelope.Session == nil {
		return nil, nil
	}
	session := envelope.Session.toOAuthSession()
	if session.SIWCAccountID <= 0 || session.CreatedAt.IsZero() || time.Since(session.CreatedAt) > openai.SessionTTL {
		return nil, nil
	}
	return session, nil
}

func (s *OpenAISIWCService) deleteSIWCSession(ctx context.Context, id string) error {
	if s.sharedSessions == nil {
		s.sessions.Delete(id)
		return nil
	}
	if siwcSessionKey(id) != nil {
		return nil
	}
	sharedCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.sharedSessions.Delete(sharedCtx, id); err != nil {
		return siwcSessionStorageUnavailable()
	}
	return nil
}
