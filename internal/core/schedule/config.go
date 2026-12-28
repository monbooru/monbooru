package schedule

import (
	"fmt"
	"regexp"
	"slices"
)

// Off overrides every per-action flag without clearing them.
const (
	ScheduleAtTime        = "at_time"
	ScheduleAtTimeCatchup = "at_time_catchup"
	ScheduleOnStart       = "on_start"
	ScheduleOff           = "off"
)

var ScheduleModes = []string{ScheduleAtTime, ScheduleAtTimeCatchup, ScheduleOnStart, ScheduleOff}

func IsValidScheduleMode(v string) bool { return slices.Contains(ScheduleModes, v) }

const (
	ActionSyncGallery       = "sync_gallery"
	ActionRemoveOrphans     = "remove_orphans"
	ActionFindRelationPairs = "find_relation_pairs"
)

// A SchedulePlan is what the daily pass reads of the schedule: its clock,
// every action in the pass's order, the ones that are on, the plugins'
// steps among them, and the galleries an action is narrowed to.
type SchedulePlan struct {
	Time, Mode string
	Actions    []string
	On         []string
	Plugins    []string
	Galleries  map[string][]string
}

func (p SchedulePlan) EffectiveMode() string {
	if IsValidScheduleMode(p.Mode) {
		return p.Mode
	}
	return ScheduleAtTime
}

func (p SchedulePlan) Enabled(action string) bool { return slices.Contains(p.On, action) }

func (p SchedulePlan) RunsOn(action, gallery string) bool {
	if !p.Enabled(action) {
		return false
	}
	names, listed := p.Galleries[action]
	return !listed || slices.Contains(names, gallery)
}

// PluginAction names a plugin's step among the schedule's actions.
func PluginAction(name, slotID string) string { return name + "/" + slotID }

var PluginActionRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}/[a-z][a-z0-9-]{0,31}$`)

var scheduleTimeRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func ValidateScheduleTime(v string) error {
	if !scheduleTimeRe.MatchString(v) {
		return fmt.Errorf("schedule.time %q must be HH:MM (00:00-23:59)", v)
	}
	return nil
}

const DefaultScheduleTime = "01:00"
