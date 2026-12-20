package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassTag(t *testing.T) {
	assert.Equal(t, "[hard]", ClassDeadHard.Tag())
	assert.Equal(t, "[live]", ClassLive.Tag())
	assert.Equal(t, "[ ok ]", ClassNeutral.Tag())
	assert.Equal(t, "[????]", ClassUnreadable.Tag())
}

