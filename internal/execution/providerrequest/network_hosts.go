package providerrequest

import (
	"context"
	"database/sql"
	"fmt"

	"kingdom/internal/netaccess"
)

// RecordToolNetworkTx keeps the hosts an admitted tool call, such as a page
// call, asked for, with its receipt.
func RecordToolNetworkTx(ctx context.Context, tx *sql.Tx, grantID string, visits []netaccess.Visit) error {
	if len(visits) == 0 {
		return nil
	}
	var bindingID, messageID, callID string
	if err := tx.QueryRowContext(ctx, `SELECT binding_id,message_id,call_id FROM provider_tool_grants WHERE grant_id=?`, grantID).Scan(&bindingID, &messageID, &callID); err != nil {
		return fmt.Errorf("load the tool call's grant: %w", err)
	}
	return RecordNetworkTx(ctx, tx, bindingID, messageID, callID, visits)
}

// RecordNetworkTx keeps the hosts one tool call asked for. A row already
// kept is left as it was; any other row the table refuses is an error.
func RecordNetworkTx(ctx context.Context, tx *sql.Tx, bindingID, messageID, callID string, visits []netaccess.Visit) error {
	for _, visit := range visits {
		if _, err := tx.ExecContext(ctx, `INSERT INTO network_hosts(binding_id,message_id,call_id,host,port,outcome,reason,allow_entry,requests) VALUES(?,?,?,?,?,?,?,?,?)
			ON CONFLICT(binding_id,message_id,call_id,host,port,outcome) DO NOTHING`,
			bindingID, messageID, callID, visit.Host, visit.Port, string(visit.Outcome), visit.Reason, visit.Entry, visit.Requests); err != nil {
			return fmt.Errorf("record network host %s: %w", visit.Host, err)
		}
	}
	return nil
}
