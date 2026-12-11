//go:build integration

package webui

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// createUser inserts one row of the frozen schema and removes it afterwards.
func createUser(t *testing.T, pool *pgxpool.Pool) int32 {
	t.Helper()
	email := fmt.Sprintf("appearance-test-%d@plmail.test", time.Now().UnixNano())
	var id int32
	err := pool.QueryRow(context.Background(), `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Appearance', 'Test', now(), now())
		RETURNING id`, email).Scan(&id)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, id)
	})
	return id
}

// The round trip the settings screen promises: what it saves is what the next
// page load reads back, out of the row and not out of this process.
func TestAppearancePersistsInTheUserRow(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	userID := createUser(t, pool)

	// A new row carries the reference's column defaults: 'paper', comfortable, 1.
	// This port has no paper tokens, so the read reports the default token set.
	stored, err := LoadAppearance(ctx, pool, userID)
	if err != nil {
		t.Fatalf("load a fresh row: %v", err)
	}
	if want := DefaultAppearance; stored != want {
		t.Fatalf("fresh row answered %+v, want %+v", stored, want)
	}

	chosen := Appearance{Theme: "midnight", Density: "compact", FontScale: 1.125}
	if err := SaveAppearance(ctx, pool, userID, chosen); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Read the columns themselves: a passing LoadAppearance could still be a cache
	// in front of a write that never landed.
	var theme, density string
	var scale float64
	err = pool.QueryRow(ctx, `
		SELECT appearance_theme, appearance_density, appearance_font_scale
		FROM "user" WHERE id = $1`, userID).Scan(&theme, &density, &scale)
	if err != nil {
		t.Fatalf("read the columns: %v", err)
	}
	if theme != "midnight" || density != "compact" || scale != 1.125 {
		t.Fatalf("row holds %s/%s/%v, want midnight/compact/1.125", theme, density, scale)
	}

	// A second read is what the next request does.
	reloaded, err := LoadAppearance(ctx, pool, userID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded != chosen {
		t.Fatalf("reload answered %+v, want %+v", reloaded, chosen)
	}

	// Changing one setting keeps the other two, which is what the screen does on
	// a single click.
	if err := SaveAppearance(ctx, pool, userID, Appearance{Theme: "dark", Density: chosen.Density, FontScale: chosen.FontScale}); err != nil {
		t.Fatalf("change the theme: %v", err)
	}
	reloaded, err = LoadAppearance(ctx, pool, userID)
	if err != nil {
		t.Fatalf("reload after the theme change: %v", err)
	}
	if want := (Appearance{Theme: "dark", Density: "compact", FontScale: 1.125}); reloaded != want {
		t.Fatalf("after a theme change: %+v, want %+v", reloaded, want)
	}

	// A row that is gone is not a settings row, and the save says so instead of
	// reporting success for an update that matched nothing.
	pool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID)
	if err := SaveAppearance(ctx, pool, userID, chosen); err != ErrNoUser {
		t.Fatalf("save to a deleted row = %v, want ErrNoUser", err)
	}
	if _, err := LoadAppearance(ctx, pool, userID); err != ErrNoUser {
		t.Fatalf("load of a deleted row = %v, want ErrNoUser", err)
	}
}
