package processguardian

import "os"

func guardianReservation(wireSpec) ([]*os.File, error) { return nil, nil }

// The Linux guardian inherits no reservation: its relay reaches exact
// loopback endpoints.
func guardianReservationDescriptors(wireSpec) int { return 0 }
