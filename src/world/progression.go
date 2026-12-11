package world

import (
	"fmt"
	"math"

	"sshrpg/src/domain"
)

func (p *activePlayer) grantExperience(reward int64) {
	if p.Level == domain.MaxCharacterLevel {
		return
	}
	level, points := p.Level, p.SkillPoints
	grantExperience(&p.Player, reward)
	var message string
	if p.Level != level {
		message = fmt.Sprintf("Level up! Reached level %d (+%d SP)", p.Level, p.SkillPoints-points)
	} else {
		message = fmt.Sprintf("Gained %d XP", reward)
	}
	sendEvent(p, Event{Kind: EventProgression, Message: message})
}

func (p *activePlayer) spendSkillPoint(skill string) bool {
	if p.SkillPoints < 1 {
		return false
	}
	switch skill {
	case "attack":
		p.Attack++
	case "defense":
		p.Defense++
	case "vitality":
		p.Vitality++
		p.MaxHealth += vitalityHealthPerRank
		p.Health += vitalityHealthPerRank
	default:
		return false
	}
	p.SkillPoints--
	return true
}

// gainLevels is called only with levels that fit below or at the cap.
func (p *Player) gainLevels(levels int) {
	p.Level += levels
	p.SkillPoints += min(levels, math.MaxInt-p.SkillPoints)
	if p.Level == domain.MaxCharacterLevel {
		p.Experience = 0
	}
}

// ExperienceToNextLevel returns the quadratic XP requirement, or zero at the cap.
func ExperienceToNextLevel(level int) int64 {
	if level >= domain.MaxCharacterLevel {
		return 0
	}
	value := int64(max(level, 1))
	return 100 * value * value
}

func grantExperience(player *Player, reward int64) {
	if reward <= 0 || player.Level >= domain.MaxCharacterLevel {
		return
	}
	player.Experience += min(reward, math.MaxInt64-player.Experience)
	for player.Level < domain.MaxCharacterLevel {
		requirement := ExperienceToNextLevel(player.Level)
		if player.Experience < requirement {
			return
		}
		player.Experience -= requirement
		player.gainLevels(1)
	}
}
