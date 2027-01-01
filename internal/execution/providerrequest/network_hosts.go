package providerrequest

import (
	"context"
	"database/sql"
	"fmt"

	"kingdom/internal/netaccess"
)

// RecordNetworkTx keeps the hosts one tool call asked for. A call's visits
// are written once; a replayed completion keeps the first.
func RecordNetworkTx(ctx context.Context, tx *sql.Tx, bindingID, messageID, callID string, visits []netaccess.Visit) error {
	for _, visit := range visits {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO network_hosts(binding_id,message_id,call_id,host,port,outcome,reason,allow_entry,requests) VALUES(?,?,?,?,?,?,?,?,?)`,
			bindingID, messageID, callID, visit.Host, visit.Port, string(visit.Outcome), visit.Reason, visit.Entry, visit.Requests); err != nil {
			return fmt.Errorf("record network host %s: %w", visit.Host, err)
		}
	}
	return nil
}
