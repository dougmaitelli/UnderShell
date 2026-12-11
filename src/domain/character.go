// Package domain contains game-facing models and validation.
package domain

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalidCharacterName = errors.New("name must be 3-20 printable characters")
var ErrInvalidCharacterRole = errors.New("role must be user, moderator, or admin")

const DefaultStartingGold = 100
const MaxCharacterLevel = 1000

type CharacterRole string

const (
	CharacterRoleUser      CharacterRole = "user"
	CharacterRoleModerator CharacterRole = "moderator"
	CharacterRoleAdmin     CharacterRole = "admin"
)

func ValidateCharacterRole(role CharacterRole) error {
	switch role {
	case CharacterRoleUser, CharacterRoleModerator, CharacterRoleAdmin:
		return nil
	default:
		return ErrInvalidCharacterRole
	}
}

// Character is the game-facing representation of a character. Database
// identity and ORM metadata intentionally do not belong in this model.
type Character struct {
	ID          int64
	Name        string
	Role        CharacterRole
	Banned      bool
	AreaID      string
	X           int
	Y           int
	Level       int
	Experience  int64
	SkillPoints int
	Attack      int
	Defense     int
	Vitality    int
	Gold        int
}

// CharacterCheckpoint is the location and progression saved together by the world.
// Gold belongs to economic transactions and is not part of a checkpoint.
type CharacterCheckpoint struct {
	AreaID      string
	X           int
	Y           int
	Level       int
	Experience  int64
	SkillPoints int
	Attack      int
	Defense     int
	Vitality    int
}

// CharacterNameKey is the storage and lookup identity for a display name.
// SimpleFold enumerates a rune's EqualFold class in increasing order, wrapping
// to its smallest member. Do not normalize accents or expand multi-rune folds.
func CharacterNameKey(name string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf {
			if r >= 'a' && r <= 'z' {
				return r - 'a' + 'A'
			}
			return r
		}
		next := unicode.SimpleFold(r)
		for next > r {
			next = unicode.SimpleFold(next)
		}
		return next
	}, strings.TrimSpace(name))
}

func ValidateCharacterName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) < 3 || utf8.RuneCountInString(value) > 20 {
		return "", ErrInvalidCharacterName
	}
	for _, r := range value {
		if unicode.IsControl(r) || !unicode.IsPrint(r) {
			return "", ErrInvalidCharacterName
		}
	}
	return value, nil
}
