package repository

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"sshrpg/src/domain"
	"sshrpg/src/persistence"
)

func TestCharacterIdentityAndPersistence(t *testing.T) {
	database, err := persistence.Open(filepath.Join(t.TempDir(), "game.db"))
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
	banned, err := characters.SetBanned(ctx, "aRiA", true)
	if err != nil {
		t.Fatal(err)
	}
	if !banned.Banned || banned.ID != created.ID {
		t.Fatalf("banned character = %#v", banned)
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
	if _, err := characters.SetBanned(ctx, "ARIA", false); err != nil {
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
	database, err := persistence.Open(filepath.Join(t.TempDir(), "game.db"))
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

func closeDatabase(t *testing.T, database *persistence.Database) {
	t.Helper()
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
}
