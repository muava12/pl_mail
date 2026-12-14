// Command plmail-session mints the browser session an e2e run starts from.
//
// The deployed app's owner signs in with a password and a TOTP code. A browser
// suite that typed either would depend on a secret, and a suite that skips the
// login would prove nothing about the app. So the session is made here, once,
// with the server's own sealing (internal/auth), and written as the
// storageState file Playwright loads. Every later run starts signed in, and the
// cookie survives a browser restart because it is not a browser thing at all.
//
// The cookie it writes is the real one: same key (APP_ENCRYPTION_KEY), same
// payload, and the same password fingerprint the app checks on every request.
// A password change or a reset therefore ends it, which is the point.
//
// Usage:
//
//	APP_ENCRYPTION_KEY=... DATABASE_URL=... plmail-session \
//	  -email owner@example.com -out /path/browser-state.json
//
// It prints the path, the address and the expiry, and never the cookie: the
// file it writes is a live credential for the whole session lifetime, so it is
// created mode 600 and must stay that way.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("plmail-session: %v", err)
	}
}

// storageState is the file shape Playwright's `storageState` option reads. Only
// the cookie jar is filled: the suite needs no localStorage and no IndexedDB, and
// a file that carried them would be a second thing to expire silently.
type storageState struct {
	Cookies []storageCookie `json:"cookies"`
	// Origins stays an empty array, never null: Playwright reads storageState as
	// a strict shape and refuses null with "expected array, got object".
	Origins []any `json:"origins"`
}

// storageCookie is Playwright's cookie: expires is seconds since the epoch, and
// sameSite is its own spelling of the attribute the server sets.
type storageCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite"`
}

func run() error {
	var (
		email  = flag.String("email", "", "the account the session is minted for")
		out    = flag.String("out", "", "the storageState file to write (mode 600)")
		origin = flag.String("origin", "https://mail.otomates.my.id", "the site the cookie belongs to")
		dsn    = flag.String("dsn", os.Getenv("DATABASE_URL"), "Postgres DSN (default $DATABASE_URL)")
	)
	flag.Parse()

	if strings.TrimSpace(*email) == "" || *out == "" {
		flag.Usage()
		return fmt.Errorf("-email and -out are required")
	}
	if strings.TrimSpace(*dsn) == "" {
		return fmt.Errorf("no DSN: pass -dsn or set DATABASE_URL")
	}
	site, err := url.Parse(*origin)
	if err != nil || site.Hostname() == "" {
		return fmt.Errorf("-origin %q is not a URL", *origin)
	}
	if site.Scheme != "https" && site.Scheme != "http" {
		return fmt.Errorf("-origin %q must be http or https", *origin)
	}

	// The key first. Without it the server's sessions are random to the process,
	// so a cookie minted here would be refused by a different one: that is worth
	// failing on, not writing a file that looks fine.
	key, stable, err := auth.KeyFromEnv()
	if err != nil {
		return fmt.Errorf("session key: %w", err)
	}
	if !stable {
		return fmt.Errorf("APP_ENCRYPTION_KEY is not usable, so the server's sessions live in one process; " +
			"set it to the base64 key the deployment runs with")
	}
	sessions := auth.NewSessions(key)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := store.Open(ctx, *dsn)
	if err != nil {
		return fmt.Errorf("open the database: %w", err)
	}
	defer st.Close()

	user, err := st.UserByEmail(ctx, *email)
	if err != nil {
		return fmt.Errorf("read %s: %w", *email, err)
	}
	if user.PasswordHash == "" {
		return fmt.Errorf("%s has no password on its row, so no session can be bound to it", user.Email)
	}

	sess := sessions.New(user.ID, user.Email, user.PasswordHash)
	value, err := sessions.Seal(sess)
	if err != nil {
		return err
	}

	// Read the cookie back the way a request does, so a wrong key or a bad print
	// fails here instead of as a login form in a browser run.
	opened, err := sessions.Open(value)
	if err != nil {
		return fmt.Errorf("the minted cookie does not open: %w", err)
	}
	if opened.UserID != user.ID || !sessions.Match(opened, user.PasswordHash) {
		return fmt.Errorf("the minted cookie does not name %s, or does not match its password", user.Email)
	}

	state := storageState{
		Origins: []any{},
		Cookies: []storageCookie{{
			Name:   auth.CookieName,
			Value:  value,
			Domain: site.Hostname(),
			Path:   "/",
			// Playwright wants seconds since the epoch, and the session's own
			// expiry is what the cookie carries: one clock, no second TTL.
			Expires:  float64(sess.Expiry.Unix()),
			HTTPOnly: true,
			Secure:   site.Scheme == "https",
			SameSite: "Lax",
		}},
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')

	if dir := filepath.Dir(*out); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	file, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	if _, err := file.Write(body); err != nil {
		file.Close()
		return fmt.Errorf("write %s: %w", *out, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	// An existing file keeps its old mode through O_TRUNC, so set it again.
	if err := os.Chmod(*out, 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", *out, err)
	}

	fmt.Printf("wrote %s for %s at %s, session expires %s (%dh)\n",
		*out, user.Email, site.Hostname(),
		sess.Expiry.UTC().Format(time.RFC3339),
		int(time.Until(sess.Expiry).Hours()))
	return nil
}
