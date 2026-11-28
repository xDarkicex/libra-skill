package store

import (
	"sync"

	"github.com/xDarkicex/libravdb/libravdb"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// Fixed global edge-kind numbers (§3.5).
//
// Registered once at startup before any database is opened so libravdb's
// process-wide EdgeKindRegistry never encounters a name/number conflict.
const (
	EdgeKindNext       uint8 = 1
	EdgeKindBranch     uint8 = 2
	EdgeKindOnFailure  uint8 = 3
	EdgeKindReference  uint8 = 4
	EdgeKindUsesScript uint8 = 5
	EdgeKindUsesAsset  uint8 = 6
	EdgeKindRequires   uint8 = 7
	EdgeKindRelatedTo  uint8 = 8
)

var edgeKindNumbers = map[model.EdgeKind]uint8{
	model.EdgeNext:       EdgeKindNext,
	model.EdgeBranch:     EdgeKindBranch,
	model.EdgeOnFailure:  EdgeKindOnFailure,
	model.EdgeReference:  EdgeKindReference,
	model.EdgeUsesScript: EdgeKindUsesScript,
	model.EdgeUsesAsset:  EdgeKindUsesAsset,
	model.EdgeRequires:   EdgeKindRequires,
	model.EdgeRelatedTo:  EdgeKindRelatedTo,
}

var edgeKindNames = map[uint8]model.EdgeKind{
	EdgeKindNext:       model.EdgeNext,
	EdgeKindBranch:     model.EdgeBranch,
	EdgeKindOnFailure:  model.EdgeOnFailure,
	EdgeKindReference:  model.EdgeReference,
	EdgeKindUsesScript: model.EdgeUsesScript,
	EdgeKindUsesAsset:  model.EdgeUsesAsset,
	EdgeKindRequires:   model.EdgeRequires,
	EdgeKindRelatedTo:  model.EdgeRelatedTo,
}

var registerEdgesOnce sync.Once

// RegisterEdgeKinds registers the 8 fixed directed edge kinds in libravdb.
func RegisterEdgeKinds() {
	registerEdgesOnce.Do(func() {
		for kind, num := range edgeKindNumbers {
			libravdb.RegisterEdgeKindWithDirection(string(kind), num, false)
		}
	})
}

// EdgeKindNumber returns the fixed uint8 edge kind number for kind.
func EdgeKindNumber(kind model.EdgeKind) (uint8, bool) {
	n, ok := edgeKindNumbers[kind]
	return n, ok
}

// EdgeKindFromNumber returns the model.EdgeKind for a stored uint8 number.
func EdgeKindFromNumber(num uint8) (model.EdgeKind, bool) {
	k, ok := edgeKindNames[num]
	return k, ok
}
