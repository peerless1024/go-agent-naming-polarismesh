/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package main

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	agentskill "trpc.group/trpc-go/trpc-agent-go/skill"
)

type fakeSkillRepository struct {
	skills map[string]*agentskill.Skill
}

func (f *fakeSkillRepository) Summaries() []agentskill.Summary {
	result := make([]agentskill.Summary, 0, len(f.skills))
	for name, skill := range f.skills {
		summary := skill.Summary
		if summary.Name == "" {
			summary.Name = name
		}
		result = append(result, summary)
	}
	return result
}

func (f *fakeSkillRepository) Get(name string) (*agentskill.Skill, error) {
	skill, ok := f.skills[name]
	if !ok {
		return nil, fmt.Errorf("skill %q not found", name)
	}
	return skill, nil
}

func (*fakeSkillRepository) Path(string) (string, error) {
	return "", nil
}

func TestSkillCommandAgentReply(t *testing.T) {
	empty := &skillCommandAgent{name: "agent", repository: &fakeSkillRepository{}}
	require.Equal(t, "No skills", empty.reply("/skill-list"))
	require.Equal(t, "Skill not found: weather", empty.reply("/skill weather"))

	repository := &fakeSkillRepository{skills: map[string]*agentskill.Skill{
		"weather": {
			Summary: agentskill.Summary{Name: "weather", Description: "weather skill"},
			Body:    "# Weather\n\nPOLARIS_SKILL_MARKER=weather-body\n",
		},
	}}
	agent := &skillCommandAgent{name: "agent", repository: repository}
	require.Equal(t, "weather", agent.reply("/skill-list"))
	require.Equal(t, "weather\n\n# Weather\n\nPOLARIS_SKILL_MARKER=weather-body\n",
		agent.reply("/skill weather"))
	require.Equal(t, "Echo: hello", agent.reply("hello"))
}
