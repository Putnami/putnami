package agentsession

import (
	"context"
	"errors"
	"time"

	collab "go.putnami.dev/protocol/collaboration"
)

// stageMarksMax bounds the stage marks one session cache keeps.
const stageMarksMax = 64

// StageMark is one loop stage `agent stage` recorded for a session, and when.
type StageMark struct {
	Stage collab.LoopStage `json:"stage"`
	// At is when the session entered the stage; zero for the one stage a
	// cache written before marks were kept holds.
	At time.Time `json:"at"`
}

// appendStageMark adds stage to marks unless it is already the last one, and
// keeps the newest stageMarksMax.
func appendStageMark(marks []StageMark, stage collab.LoopStage, at time.Time) []StageMark {
	if n := len(marks); n > 0 && marks[n-1].Stage == stage {
		return marks
	}
	marks = append(marks, StageMark{Stage: stage, At: at.UTC()})
	if len(marks) > stageMarksMax {
		marks = append([]StageMark(nil), marks[len(marks)-stageMarksMax:]...)
	}
	return marks
}

// SessionStages is what the current session recorded with `agent stage`.
type SessionStages struct {
	Engine  string
	Session string
	Stages  []StageMark
}

// RecordedStages reads the loop stages the current session recorded, oldest
// first: the session `agent stage` would record a stage for. It writes
// nothing. A session that recorded a stage before marks were kept answers
// that one stage, with no time. It fails when no session of this checkout is
// found, and names why.
func (e *Env) RecordedStages(ctx context.Context) (SessionStages, error) {
	files, _, found := e.currentSession(ctx)
	if !found {
		return SessionStages{}, errors.New("no agent session found for this checkout: " + e.noSessionCause())
	}
	cache, err := files.read()
	if err != nil {
		return SessionStages{}, err
	}
	if cache == nil {
		return SessionStages{}, errors.New("the session of this checkout has no cache yet")
	}
	stages := append([]StageMark(nil), cache.Stages...)
	if len(stages) == 0 && cache.Stage != "" {
		stages = []StageMark{{Stage: cache.Stage}}
	}
	return SessionStages{Engine: cache.Engine, Session: cache.Session, Stages: stages}, nil
}
