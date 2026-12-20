// Package apply holds the gate, confirm digest, and gated executor.
package apply

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

// Digest binds the confirmation token to the proof: target + sorted
// (finalizer:state:attribution) triples + observed resourceVersion (safety-model.md §3) + the
// orphans that would be deleted.
func Digest(ref model.ResourceRef, verdicts []model.Verdict, resourceVersion string, orphans []model.ResourceRef) string {
	pairs := make([]string, 0, len(verdicts))
	for _, v := range verdicts {
		pairs = append(pairs, v.Finalizer+":"+string(v.State)+":"+v.Owner.MatchReason)
	}
	sort.Strings(pairs)
	deletes := make([]string, 0, len(orphans))
	for _, o := range orphans {
		deletes = append(deletes, o.String())
	}
	sort.Strings(deletes)
	canonical := strings.Join([]string{ref.String(), strings.Join(pairs, ","), resourceVersion, strings.Join(deletes, ",")}, "|")
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])[:12]
}
