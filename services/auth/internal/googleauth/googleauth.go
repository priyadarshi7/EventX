// Package googleauth is the real Google sign-in: oauth2 code exchange with
// PKCE, then OIDC verification of the ID token.
package googleauth

import (
	"context"
	"errors"
	"fmt"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
)

type Provider struct {
	cfg      *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// New fetches Google's discovery document (endpoints and signing keys URL),
// so it needs network access and fails fast at startup if that is broken.
func New(ctx context.Context, clientID, clientSecret, redirectURL string) (*Provider, error) {
	p, err := oidc.NewProvider(ctx, "https://accounts.google.com")
	if err != nil {
		return nil, fmt.Errorf("google oidc discovery: %w", err)
	}
	return &Provider{
		cfg: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURL:  redirectURL,
			Endpoint:     p.Endpoint(),
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		},
		// Verify checks signature (Google's keys), issuer, expiry and that the
		// audience is OUR client id: a token minted for another app is rejected.
		verifier: p.Verifier(&oidc.Config{ClientID: clientID}),
	}, nil
}

func (p *Provider) AuthCodeURL(state, verifier string) string {
	return p.cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
}

func (p *Provider) Exchange(ctx context.Context, code, verifier string) (httpapi.GoogleClaims, error) {
	tok, err := p.cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return httpapi.GoogleClaims{}, fmt.Errorf("exchange code: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		return httpapi.GoogleClaims{}, errors.New("no id_token in token response")
	}
	idTok, err := p.verifier.Verify(ctx, rawID)
	if err != nil {
		return httpapi.GoogleClaims{}, fmt.Errorf("verify id_token: %w", err)
	}
	var c struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := idTok.Claims(&c); err != nil {
		return httpapi.GoogleClaims{}, fmt.Errorf("decode claims: %w", err)
	}
	return httpapi.GoogleClaims{Subject: idTok.Subject, Email: c.Email, EmailVerified: c.EmailVerified, Name: c.Name}, nil
}
