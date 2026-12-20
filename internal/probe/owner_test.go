package probe

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

func TestNamedWorkloadIsDeadOnlyWhenNothingByThatNameExists(t *testing.T) {
	for _, tc := range []struct {
		found      []string
		unreadable string
		want       model.Class
	}{
		{nil, "", model.ClassDeadHard},
		{[]string{"Deployment"}, "", model.ClassLive},
		{[]string{"DaemonSet"}, "x", model.ClassLive},
		{nil, "x", model.ClassUnreadable},
	} {
		ev := NamedWorkload("ops/c", tc.found, tc.unreadable)
		assert.Len(t, ev, 1)
		assert.Equal(t, tc.want, ev[0].Class, "%v %q", tc.found, tc.unreadable)
		assert.Equal(t, model.SourceWorkloads, ev[0].Source)
	}
}
