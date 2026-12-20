package session

import (
	"errors"
	"testing"
)

func TestAbandonStatusAndRevision(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, tc := range []struct {
		status, want string
		revision     int64
		err          error
	}{
		{StatusActive, StatusAbandoned, 43, nil},
		{StatusReadyToFinish, StatusAbandoned, 43, nil},
		{StatusFailed, StatusAbandoned, 43, nil},
		{StatusAbandoned, StatusAbandoned, 42, nil},
		{StatusAborted, StatusAborted, 42, ErrSessionConflict},
		{StatusFinished, StatusFinished, 42, ErrSessionConflict},
	} {
		status := tc.status
		t.Run(status, func(t *testing.T) {
			s := &Session{SessionID: status, Status: status, Revision: 42}
			if err := store.Create(s); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err := store.Abandon(status)
				if !errors.Is(err, tc.err) {
					t.Fatal(err)
				}
				current, err := store.Load(status)
				if err != nil || current.Status != tc.want || current.Revision != tc.revision {
					t.Fatalf("got %+v %v", current, err)
				}
			}
		})
	}
}
