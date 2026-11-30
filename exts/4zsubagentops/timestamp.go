package subagentops

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// protoTimestampOf converts the snapshot's start time. A zero time carries no
// timestamp: the field is optional and the console renders a missing start as
// unknown rather than inventing the epoch.
func protoTimestampOf(start time.Time) *timestamppb.Timestamp {
	if start.IsZero() {
		return nil
	}
	return timestamppb.New(start)
}
