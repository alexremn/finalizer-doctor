package probe

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

func TestNamedWorkloadIsDeadOnlyWhenNothingByThatNameExists(t *testing.T) {
	for _, tc := range []struct {
		found      []string
		unreadable bool
		want       model.Class
	}{
		{nil, false, model.ClassDeadHard},
		{[]string{"Deployment"}, false, model.ClassLive},
		{[]string{"DaemonSet"}, true, model.ClassLive},
		{nil, true, model.ClassUnreadable},
	} {
		ev := NamedWorkload("ops/c", tc.found, tc.unreadable)
		assert.Len(t, ev, 1)
		assert.Equal(t, tc.want, ev[0].Class, "%v %v", tc.found, tc.unreadable)
		assert.Equal(t, model.SourceWorkloads, ev[0].Source)
	}
}
