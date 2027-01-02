package dto

// PlatformFeeRequest sets Zentrix's fee of one symbol of a broker.
type PlatformFeeRequest struct {
	Symbol    string `json:"symbol" example:"XAUUSD"` // * is the default of every other symbol
	UsdPerLot string `json:"usd_per_lot" example:"1.5"`
}

// PlatformTransferRequest is USDT somebody sent from the treasury to Zentrix's own wallet.
type PlatformTransferRequest struct {
	Amount        string `json:"amount" example:"100.5"`
	ToAddress     string `json:"to_address" example:"0x52908400098527886E0F7030069857D2E4169EE7"`
	TxHash        string `json:"tx_hash" example:"0x88df016429689c079f3b2f6ad39fa052532c56795b733da78a91ebe6a713944b"`
	TransferredAt string `json:"transferred_at" example:"2027-01-02T08:00:00Z"`
	Note          string `json:"note" example:"December fees"`
}
