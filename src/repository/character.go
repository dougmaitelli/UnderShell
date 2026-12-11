package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"sshrpg/src/domain"
	"sshrpg/src/persistence/entity"
)

var (
	ErrCharacterNameTaken = errors.New("that name is already taken")
	ErrCharacterKeyExists = errors.New("a character already exists for that SSH key")
	ErrCharacterNotFound  = errors.New("character not found")
)

type CreateCharacterParams struct {
	KeyFingerprint string
	PublicKeyType  string
	PublicKey      string
	Name           string
}

// CharacterRepository is the data-access contract used by the application.
// Its callers work only with domain models, never persistence entities.
type CharacterRepository interface {
	FindByFingerprint(context.Context, string) (*domain.Character, error)
	Create(context.Context, CreateCharacterParams) (*domain.Character, error)
	UpdateRole(context.Context, int64, domain.CharacterRole) error
	SetBanned(context.Context, string, bool) (*domain.Character, error)
}

type BunCharacterRepository struct {
	db bun.IDB
}

func NewCharacterRepository(db bun.IDB) *BunCharacterRepository {
	return &BunCharacterRepository{db: db}
}

func (r *BunCharacterRepository) FindByFingerprint(
	ctx context.Context,
	fingerprint string,
) (*domain.Character, error) {
	character := new(domain.Character)
	err := r.checkpointQuery().
		ColumnExpr("c.id, c.name, c.role, c.banned, COALESCE(p.gold, ?) AS gold", domain.DefaultStartingGold).
		Where("c.key_fingerprint = ?", fingerprint).
		Scan(ctx, character)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find character by fingerprint: %w", err)
	}
	character.Role = roleOrUser(character.Role)
	return character, nil
}

// Read both halves in a single statement so a concurrent save cannot split the snapshot.
func (r *BunCharacterRepository) checkpointQuery() *bun.SelectQuery {
	return r.db.NewSelect().
		TableExpr("characters AS c").
		Join("LEFT JOIN character_locations AS l ON l.character_id = c.id").
		Join("LEFT JOIN character_progress AS p ON p.character_id = c.id").
		ColumnExpr(`COALESCE(l.area_id, '') AS area_id, COALESCE(l.x, 0) AS x, COALESCE(l.y, 0) AS y,
			COALESCE(p.level, 1) AS level, COALESCE(p.experience, 0) AS experience,
			COALESCE(p.skill_points, 0) AS skill_points, COALESCE(p.attack, 0) AS attack,
			COALESCE(p.defense, 0) AS defense, COALESCE(p.vitality, 0) AS vitality`)
}

func (r *BunCharacterRepository) LoadCheckpoint(
	ctx context.Context,
	id int64,
) (domain.CharacterCheckpoint, error) {
	var checkpoint domain.CharacterCheckpoint
	err := r.checkpointQuery().Where("c.id = ?", id).Scan(ctx, &checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CharacterCheckpoint{}, ErrCharacterNotFound
	}
	if err != nil {
		return domain.CharacterCheckpoint{}, fmt.Errorf("load character checkpoint: %w", err)
	}
	return checkpoint, nil
}

func (r *BunCharacterRepository) Create(
	ctx context.Context,
	params CreateCharacterParams,
) (*domain.Character, error) {
	name, err := domain.ValidateCharacterName(params.Name)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	record := &entity.Character{
		KeyFingerprint: params.KeyFingerprint,
		PublicKeyType:  params.PublicKeyType,
		PublicKey:      params.PublicKey,
		Name:           name,
		Role:           string(domain.CharacterRoleUser),
		CreatedAt:      now,
		LastSeenAt:     now,
	}
	_, err = r.db.NewInsert().Model(record).Exec(ctx)
	if err != nil {
		lower := strings.ToLower(err.Error())
		switch {
		case strings.Contains(lower, "characters_name_ci_unique"),
			strings.Contains(lower, "characters.name"):
			return nil, ErrCharacterNameTaken
		case strings.Contains(lower, "characters_key_fingerprint_key"),
			strings.Contains(lower, "characters.key_fingerprint"):
			return nil, ErrCharacterKeyExists
		default:
			return nil, fmt.Errorf("create character: %w", err)
		}
	}
	return toDomain(record), nil
}

func (r *BunCharacterRepository) UpdateRole(
	ctx context.Context,
	id int64,
	role domain.CharacterRole,
) error {
	if err := domain.ValidateCharacterRole(role); err != nil {
		return err
	}
	result, err := r.db.NewUpdate().
		Model((*entity.Character)(nil)).
		Set("role = ?", role).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("update character role: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated character role count: %w", err)
	}
	if affected == 0 {
		return ErrCharacterNotFound
	}
	return nil
}

func (r *BunCharacterRepository) SetBanned(
	ctx context.Context,
	name string,
	banned bool,
) (*domain.Character, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	record := new(entity.Character)
	err := r.db.NewSelect().
		Model(record).
		Where("LOWER(name) = ?", name).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCharacterNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find character for ban update: %w", err)
	}
	if _, err := r.db.NewUpdate().
		Model(record).
		Set("banned = ?", banned).
		WherePK().
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("update character ban: %w", err)
	}
	record.Banned = banned
	return toDomain(record), nil
}

func (r *BunCharacterRepository) SaveCheckpoint(
	ctx context.Context,
	id int64,
	checkpoint domain.CharacterCheckpoint,
) error {
	if checkpoint.Level < 1 || checkpoint.Experience < 0 || checkpoint.SkillPoints < 0 ||
		checkpoint.Attack < 0 || checkpoint.Defense < 0 || checkpoint.Vitality < 0 {
		return errors.New("invalid character progress")
	}
	return r.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		location := &entity.CharacterLocation{
			CharacterID: id, AreaID: checkpoint.AreaID, X: checkpoint.X, Y: checkpoint.Y,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		if _, err := tx.NewInsert().Model(location).
			On("CONFLICT (character_id) DO UPDATE").
			Set("area_id = EXCLUDED.area_id").
			Set("x = EXCLUDED.x").
			Set("y = EXCLUDED.y").
			Set("updated_at = EXCLUDED.updated_at").
			Exec(ctx); err != nil {
			return fmt.Errorf("save checkpoint location: %w", err)
		}

		progress := &entity.CharacterProgress{
			CharacterID: id, Level: checkpoint.Level, Experience: checkpoint.Experience,
			SkillPoints: checkpoint.SkillPoints, Attack: checkpoint.Attack,
			Defense: checkpoint.Defense, Vitality: checkpoint.Vitality,
		}
		// New progress rows receive the schema's starting balance. An existing
		// balance, including one concurrently initialized by a trade, is untouched.
		if _, err := tx.NewInsert().Model(progress).ExcludeColumn("gold").
			On("CONFLICT (character_id) DO UPDATE").
			Set("level = EXCLUDED.level").
			Set("experience = EXCLUDED.experience").
			Set("skill_points = EXCLUDED.skill_points").
			Set("attack = EXCLUDED.attack").
			Set("defense = EXCLUDED.defense").
			Set("vitality = EXCLUDED.vitality").
			Exec(ctx); err != nil {
			return fmt.Errorf("save checkpoint progress: %w", err)
		}
		return nil
	})
}

func toDomain(record *entity.Character) *domain.Character {
	return &domain.Character{
		ID: record.ID, Name: record.Name, Banned: record.Banned,
		Role:  roleOrUser(domain.CharacterRole(record.Role)),
		Level: 1, Gold: domain.DefaultStartingGold,
	}
}

func roleOrUser(role domain.CharacterRole) domain.CharacterRole {
	if domain.ValidateCharacterRole(role) != nil {
		return domain.CharacterRoleUser
	}
	return role
}
