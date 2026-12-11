package domain

// Economy is an immutable snapshot of a character's persisted economic state.
// Revisions are comparable only for snapshots of the same character.
type Economy struct {
	Revision  int64
	Inventory *Inventory
	Gold      int
	Quests    []CharacterQuest
}
