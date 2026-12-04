package daemon

import (
	"context"
	"github.com/containerd/errdefs"
)

func sharedCreateUnknown() error {
	return problem("shared_uncertain", "shared server create outcome unknown; obligation retained; retry shared start or retire the generation with shared destroy")
}

// pinSharedID commits immutable identity before it can grant lifecycle authority.
func (s *store) pinSharedID(record *sharedServiceRecord, id, cause string) error {
	previous := record.Server.ID
	record.Server.ID = id
	if err := s.saveShared(record, cause); err != nil {
		record.Server.ID = previous
		return err
	}
	return nil
}

// pinSharedServer authenticates late effects; absence alone never joins a create.
// The caller holds the exact generation lock.
func (s *store) pinSharedServer(ctx context.Context, d *dockerEngine, record *sharedServiceRecord, cause string) error {
	if record.Server.ID != "" || record.Server.Removed {
		return nil
	}
	id, err := recoverResourceEffect(ctx, d, record.Server)
	if err == nil {
		return s.pinSharedID(record, id, cause)
	}
	if !errdefs.IsNotFound(err) {
		return sharedProviderError(err)
	}
	if record.ServerCreateOutcome == "never_submitted" || record.ServerCreateOutcome == "rejected" {
		return nil
	}
	return sharedCreateUnknown()
}
