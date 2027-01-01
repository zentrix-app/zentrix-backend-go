// Package tradesql holds the SQL rules that every service reading trades must apply in the same way.
package tradesql

// Owner is the member a trade belongs to: the one it names, else the owner of its trading account. A trade names nobody when it
// arrived before the client's first login; the account gets its owner later, and that owner never changes.
// trade and account are the aliases of transactions and trading_accounts.
func Owner(trade, account string) string {
	return "COALESCE(" + trade + ".tenant_user_id, " + account + ".tenant_user_id)"
}

// OwnerLookup is Owner for a query that does not join trading_accounts.
func OwnerLookup(trade string) string {
	return "COALESCE(" + trade + ".tenant_user_id, (SELECT tenant_user_id FROM trading_accounts WHERE id = " + trade + ".trading_account_id))"
}

// OwnedBy keeps the trades whose Owner is in the uuid[] parameter members. It is spelled out, with the accounts as an array,
// because PostgreSQL cannot use an index for COALESCE or for IN (SELECT ...) under an OR.
func OwnedBy(trade, members string) string {
	return "(" + trade + ".tenant_user_id = ANY(" + members + ") OR (" + trade + ".tenant_user_id IS NULL AND " + trade +
		".trading_account_id = ANY(ARRAY(SELECT id FROM trading_accounts WHERE tenant_user_id = ANY(" + members + ")))))"
}

// SinceLink keeps the trades closed from the moment the member linked on (user-spec section 2). Close times are whole seconds.
func SinceLink(trade, member string) string {
	return trade + ".close_time >= date_trunc('second', " + member + ".linked_at)"
}
