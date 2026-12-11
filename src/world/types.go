package world

import (
	"time"

	"sshrpg/src/domain"
	"sshrpg/src/enemy"
	"sshrpg/src/item"
)

type Player struct {
	ID             int64
	Name           string
	Role           domain.CharacterRole
	AreaID         string
	X              int
	Y              int
	Health         int
	MaxHealth      int
	Level          int
	Experience     int64
	SkillPoints    int
	Attack         int
	Defense        int
	Vitality       int
	EquipmentStats item.EquipmentStats
}

// Snapshot is a read-only view shared by recipients of the same area broadcast.
// A later broadcast never modifies slices that have already been published.
type Snapshot struct {
	Area    *Area
	Players []Player
	Enemies []Enemy
	Drops   []GroundItem
}

type Enemy struct {
	ID         uint64
	Definition *enemy.Definition
	Health     int
	AreaID     string
	X          int
	Y          int
	spawnIndex int
	nextAttack time.Time
}

type GroundItem struct {
	ID     uint64
	Item   *item.Definition
	AreaID string
	X      int
	Y      int

	expiresAt time.Time
}

type Session struct {
	Token   string
	Updates <-chan Snapshot
	// Economy is private to this session. An unread snapshot is replaced by
	// newer committed state. JoinEconomy seeds it before admission returns.
	Economy <-chan *domain.Economy
	Events  <-chan Event
	Chats   <-chan ChatMessage
	Kicked  <-chan string
}

type ChatMessage struct {
	Type       ChatMessageType
	PlayerID   int64
	PlayerName string
	PlayerRole domain.CharacterRole
	Message    string
}

type ChatMessageType string

const (
	ChatMessagePlayer ChatMessageType = ""
	ChatMessageServer ChatMessageType = "server"
)

type EventKind string

const (
	EventPickup      EventKind = "pickup"
	EventProgression EventKind = "progression"
	EventCombat      EventKind = "combat"
	EventDamage      EventKind = "damage"
	EventDeath       EventKind = "death"
	EventRespawn     EventKind = "respawn"
	EventQuest       EventKind = "quest"
	EventConsumable  EventKind = "consumable"
	EventTrade       EventKind = "trade"
	EventAdmin       EventKind = "admin"
)

type Event struct {
	Kind    EventKind
	Message string
}

type AttackResult struct {
	HitIDs      []uint64
	DefeatedIDs []uint64
}

// PickupItem is the immutable inventory payload of a claimed ground drop.
type PickupItem struct {
	Receipt  string // Globally unique per claim, including later claims on a restored drop.
	ItemKey  string
	Name     string
	MaxStack int
}

type ConsumableResult struct {
	Player         Player
	Applied        bool
	HealthRestored int
}

const (
	attackRange            = 2
	pickupRange            = 2
	enemyAggroRange        = 8
	playerMaxHealth        = 10
	enemyAttackInterval    = 1500 * time.Millisecond
	horizontalMoveInterval = 75 * time.Millisecond
	verticalMoveInterval   = 100 * time.Millisecond
	vitalityHealthPerRank  = 5
	chatHistoryLimit       = 10
	chatMessageLimit       = 200
)
