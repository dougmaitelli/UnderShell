package repository

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/persistence"
)

func TestSQLiteCharacterNameIdentity(t *testing.T) {
	database, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "names.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	testCharacterNameIdentity(t, NewCharacterRepository(database.ORM()))
}

func testCharacterNameIdentity(t *testing.T, characters *BunCharacterRepository) {
	t.Helper()
	ctx := t.Context()
	create := func(name, fingerprint string) (*domain.Character, error) {
		return characters.Create(ctx, CreateCharacterParams{
			KeyFingerprint: fingerprint, PublicKeyType: "ssh-ed25519", PublicKey: fingerprint, Name: name,
		})
	}
	first, err := create("ςage", "name-key-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create("ΣAGE", "name-key-2"); !errors.Is(err, ErrCharacterNameTaken) {
		t.Fatalf("registering fold-equivalent display name: %v", err)
	}
	found, err := characters.FindByName(ctx, "  σAgE  ")
	if err != nil || found == nil || found.ID != first.ID || found.Name != "ςage" {
		t.Fatalf("canonical name lookup = (%+v, %v)", found, err)
	}
	if found, err := characters.FindByName(ctx, "not registered"); found != nil || !errors.Is(err, ErrCharacterNotFound) {
		t.Fatalf("unknown character = (%+v, %v)", found, err)
	}
	// Go's simple fold, unlike some SQL lowercasing locales, distinguishes
	// dotted capital I from ASCII i. Staff mutations must affect only one ID.
	dotted, err := create("İpek", "name-key-3")
	if err != nil {
		t.Fatal(err)
	}
	ascii, err := create("ipek", "name-key-4")
	if err != nil {
		t.Fatal(err)
	}
	if err := characters.SetBanned(ctx, dotted.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := characters.UpdateRole(ctx, ascii.ID, domain.CharacterRoleModerator); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		lookup string
		id     int64
		role   domain.CharacterRole
		banned bool
	}{
		{"İPEK", dotted.ID, domain.CharacterRoleUser, true},
		{"IPEK", ascii.ID, domain.CharacterRoleModerator, false},
	} {
		found, err := characters.FindByName(ctx, want.lookup)
		if err != nil || found == nil || found.ID != want.id {
			t.Fatalf("lookup %q = (%+v, %v)", want.lookup, found, err)
		}
		role, banned, err := characters.AccessByID(ctx, found.ID)
		if err != nil || role != want.role || banned != want.banned {
			t.Fatalf("access for %q = (%q, %t, %v)", want.lookup, role, banned, err)
		}
	}
}

func TestCharacterIdentityAndPersistence(t *testing.T) {
	database, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	characters := NewCharacterRepository(database.ORM())

	ctx := context.Background()
	created, err := characters.Create(ctx, CreateCharacterParams{
		KeyFingerprint: "SHA256:first",
		PublicKeyType:  "ssh-ed25519",
		PublicKey:      "key-one",
		Name:           "Aria",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.AreaID != "" {
		t.Fatalf("new character should not have a persisted location yet: %#v", created)
	}
	if created.Role != domain.CharacterRoleUser {
		t.Fatalf("new character role = %q, want user", created.Role)
	}
	if created.Level != 1 || created.Experience != 0 || created.SkillPoints != 0 ||
		created.Gold != domain.DefaultStartingGold {
		t.Fatalf("unexpected initial progression: %#v", created)
	}
	defaults, err := characters.LoadCheckpoint(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if defaults != (domain.CharacterCheckpoint{Level: 1}) {
		t.Fatalf("initial checkpoint = %+v", defaults)
	}
	if _, err := characters.LoadCheckpoint(ctx, created.ID+999); !errors.Is(err, ErrCharacterNotFound) {
		t.Fatalf("missing character checkpoint error = %v", err)
	}
	checkpoint := domain.CharacterCheckpoint{
		AreaID: "cavern", X: 7, Y: 9, Level: 3, Experience: 50,
		SkillPoints: 2, Attack: 4, Defense: 3, Vitality: 2,
	}
	if err := characters.SaveCheckpoint(ctx, created.ID, checkpoint); err != nil {
		t.Fatal(err)
	}
	loaded, err := characters.LoadCheckpoint(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != checkpoint {
		t.Fatalf("loaded checkpoint = %+v, want %+v", loaded, checkpoint)
	}
	if err := characters.UpdateRole(
		ctx, created.ID, domain.CharacterRoleAdmin,
	); err != nil {
		t.Fatal(err)
	}
	if err := characters.SetBanned(ctx, created.ID, true); err != nil {
		t.Fatal(err)
	}
	role, banned, err := characters.AccessByID(ctx, created.ID)
	if err != nil || !banned || role != domain.CharacterRoleAdmin {
		t.Fatalf("access after role and ban updates = (%q, %t, %v)", role, banned, err)
	}

	found, err := characters.FindByFingerprint(ctx, "SHA256:first")
	if err != nil {
		t.Fatal(err)
	}
	if found == nil || found.Name != "Aria" ||
		found.Role != domain.CharacterRoleAdmin ||
		!found.Banned ||
		found.AreaID != "cavern" ||
		found.X != 7 || found.Y != 9 ||
		found.Level != 3 || found.Experience != 50 || found.SkillPoints != 2 ||
		found.Attack != 4 || found.Defense != 3 || found.Vitality != 2 ||
		found.Gold != domain.DefaultStartingGold {
		t.Fatalf("unexpected character: %#v", found)
	}
	if err := characters.SetBanned(ctx, created.ID, false); err != nil {
		t.Fatal(err)
	}
	unbanned, err := characters.FindByFingerprint(ctx, "SHA256:first")
	if err != nil {
		t.Fatal(err)
	}
	if unbanned.Banned {
		t.Fatal("character remained banned after unban")
	}
	if err := characters.UpdateRole(ctx, created.ID, "owner"); !errors.Is(
		err, domain.ErrInvalidCharacterRole,
	) {
		t.Fatalf("invalid role update error = %v", err)
	}
	if err := characters.UpdateRole(
		ctx, created.ID+999, domain.CharacterRoleUser,
	); !errors.Is(err, ErrCharacterNotFound) {
		t.Fatalf("missing character role update error = %v", err)
	}
	if err := characters.SetBanned(ctx, created.ID+999, true); !errors.Is(err, ErrCharacterNotFound) {
		t.Fatalf("missing character ban update error = %v", err)
	}
	if _, _, err := characters.AccessByID(ctx, created.ID+999); !errors.Is(err, ErrCharacterNotFound) {
		t.Fatalf("missing character access error = %v", err)
	}

	_, err = characters.Create(ctx, CreateCharacterParams{
		KeyFingerprint: "SHA256:second",
		PublicKeyType:  "ssh-ed25519",
		PublicKey:      "key-two",
		Name:           "aria",
	})
	if !errors.Is(err, ErrCharacterNameTaken) {
		t.Fatalf("expected ErrCharacterNameTaken, got %v", err)
	}
	_, err = characters.Create(ctx, CreateCharacterParams{
		KeyFingerprint: "SHA256:first",
		PublicKeyType:  "ssh-ed25519",
		PublicKey:      "key-one",
		Name:           "Rowan",
	})
	if !errors.Is(err, ErrCharacterKeyExists) {
		t.Fatalf("expected ErrCharacterKeyExists, got %v", err)
	}
}

func TestFailedCheckpointRollsBackLocation(t *testing.T) {
	database, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	closeDatabase(t, database)
	ctx := context.Background()
	characters := NewCharacterRepository(database.ORM())
	character, err := characters.Create(ctx, CreateCharacterParams{
		KeyFingerprint: "SHA256:rollback", PublicKeyType: "ssh-ed25519",
		PublicKey: "key-rollback", Name: "Rowan",
	})
	if err != nil {
		t.Fatal(err)
	}
	before := domain.CharacterCheckpoint{AreaID: "cavern", X: 4, Level: 2, Experience: 30}
	if err := characters.SaveCheckpoint(ctx, character.ID, before); err != nil {
		t.Fatal(err)
	}
	oversized := before
	oversized.Level = domain.MaxCharacterLevel + 1
	if err := characters.SaveCheckpoint(ctx, character.ID, oversized); err == nil {
		t.Fatal("saved an above-cap checkpoint")
	}
	if _, err := database.ORM().ExecContext(ctx, `CREATE TRIGGER reject_progress
		BEFORE UPDATE ON character_progress BEGIN SELECT RAISE(ABORT, 'progress write failed'); END`); err != nil {
		t.Fatal(err)
	}
	after := domain.CharacterCheckpoint{AreaID: "town", X: 9, Level: 3, Experience: 5}
	if err := characters.SaveCheckpoint(ctx, character.ID, after); err == nil {
		t.Fatal("checkpoint save succeeded despite rejected progress update")
	}
	loaded, err := characters.LoadCheckpoint(ctx, character.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != before {
		t.Fatalf("failed save left checkpoint %+v, want %+v", loaded, before)
	}
	if _, err := database.ORM().ExecContext(ctx, "DROP TRIGGER reject_progress"); err != nil {
		t.Fatal(err)
	}
	if err := characters.SaveCheckpoint(ctx, character.ID, after); err != nil {
		t.Fatal(err)
	}
	loaded, err = characters.LoadCheckpoint(ctx, character.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != after {
		t.Fatalf("retried save left checkpoint %+v, want %+v", loaded, after)
	}
}

func closeDatabase(t *testing.T, database io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
}
