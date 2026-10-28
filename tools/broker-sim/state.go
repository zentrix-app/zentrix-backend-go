package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
)

// Client is a broker customer: an SSO identity (sub = client_id) that may own
// trading accounts and may be a partner (IB).
type Client struct {
	ClientID      string `json:"client_id"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	IsPartner     bool   `json:"is_partner"`
	PartnerCode   string `json:"partner_code,omitempty"`
}

// Trade is a closed trade plus whether its webhook was delivered, so a dropped
// webhook can be shown to be recovered by the daily statement.
type Trade struct {
	brokerv1.TradeLine
	WebhookDelivered bool `json:"webhook_delivered"`
}

// Clawback is a recall settled on the statement of StatementDate.
type Clawback struct {
	brokerv1.ClawbackLine
	StatementDate string `json:"statement_date"`
}

// State is everything the simulated broker knows. It is saved as JSON after
// every change so statements of past days survive a restart.
type State struct {
	mu   sync.Mutex
	path string

	Clients     map[string]*Client                 `json:"clients"`
	Accounts    map[string]*brokerv1.AccountUpsert `json:"accounts"`
	Trades      []*Trade                           `json:"trades"`
	Clawbacks   []*Clawback                        `json:"clawbacks"`
	NextTicket  int64                              `json:"next_ticket"`
	NextAccount int64                              `json:"next_account"`
}

func LoadState(path string) (*State, error) {
	st := &State{
		path:        path,
		Clients:     map[string]*Client{},
		Accounts:    map[string]*brokerv1.AccountUpsert{},
		NextTicket:  88800001,
		NextAccount: 51200001,
	}
	if path == "" {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("state file %s: %w", path, err)
	}
	st.path = path
	return st, nil
}

// save must be called with mu held.
func (s *State) save() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *State) UpsertClient(c Client) (*Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := c
	s.Clients[c.ClientID] = &cp
	return &cp, s.save()
}

func (s *State) Client(id string) (*Client, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Clients[id]
	if !ok {
		return nil, false
	}
	cp := *c
	return &cp, true
}

func (s *State) ClientList() []Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Client, 0, len(s.Clients))
	for _, c := range s.Clients {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ClientID < out[j].ClientID })
	return out
}

func (s *State) OpenAccount(clientID, platform, currency string) (*brokerv1.AccountUpsert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Clients[clientID]; !ok {
		return nil, fmt.Errorf("unknown client %q", clientID)
	}
	now := time.Now().UTC()
	acc := &brokerv1.AccountUpsert{
		ClientID:      clientID,
		AccountNumber: fmt.Sprint(s.NextAccount),
		Platform:      platform,
		AccountType:   brokerv1.AccountTypeFor(currency),
		Currency:      currency,
		Status:        brokerv1.AccountStatusActive,
		OpenedAt:      &now,
	}
	if err := acc.Validate(); err != nil {
		return nil, err
	}
	s.NextAccount++
	s.Accounts[acc.AccountNumber] = acc
	return acc, s.save()
}

func (s *State) Account(number string) (*brokerv1.AccountUpsert, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.Accounts[number]
	if !ok {
		return nil, false
	}
	cp := *a
	return &cp, true
}

// AddTrade assigns the next ticket and stores the trade.
func (s *State) AddTrade(t brokerv1.TradeLine) (*Trade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Ticket = fmt.Sprint(s.NextTicket)
	if err := t.Validate(); err != nil {
		return nil, err
	}
	s.NextTicket++
	tr := &Trade{TradeLine: t}
	s.Trades = append(s.Trades, tr)
	return tr, s.save()
}

func (s *State) MarkDelivered(ticket string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Trades {
		if t.Ticket == ticket {
			t.WebhookDelivered = true
		}
	}
	return s.save()
}

func (s *State) Trade(ticket string) (*Trade, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Trades {
		if t.Ticket == ticket {
			cp := *t
			return &cp, true
		}
	}
	return nil, false
}

// AddClawback records a recall of one trade on statementDate, refusing to
// recall more than the trade paid (as the real broker would).
func (s *State) AddClawback(ticket string, amount decimal.Decimal, reason, statementDate string) (*Clawback, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var orig *Trade
	for _, t := range s.Trades {
		if t.Ticket == ticket {
			orig = t
		}
	}
	if orig == nil {
		return nil, fmt.Errorf("unknown ticket %q", ticket)
	}
	recalled := decimal.Zero
	for _, c := range s.Clawbacks {
		if c.OriginalTicket == ticket {
			if c.StatementDate == statementDate {
				return nil, fmt.Errorf("ticket %s already has a clawback on the %s statement", ticket, statementDate)
			}
			recalled = recalled.Add(c.Amount)
		}
	}
	if recalled.Add(amount).GreaterThan(orig.RebateAmount) {
		return nil, fmt.Errorf("would recall %s of %s paid", recalled.Add(amount), orig.RebateAmount)
	}
	cb := &Clawback{
		ClawbackLine: brokerv1.ClawbackLine{
			OriginalTicket: ticket, AccountNumber: orig.AccountNumber,
			Amount: amount, Currency: orig.RebateCurrency, Reason: reason,
		},
		StatementDate: statementDate,
	}
	if err := cb.Validate(); err != nil {
		return nil, err
	}
	s.Clawbacks = append(s.Clawbacks, cb)
	return cb, s.save()
}

// Statement builds the daily statement for date (UTC): every client and
// account (upserts are idempotent), the trades closed that day and the
// clawbacks settled that day.
func (s *State) Statement(date string) (*brokerv1.Statement, error) {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, errors.New("date must be YYYY-MM-DD")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	st := &brokerv1.Statement{
		SchemaVersion: brokerv1.SchemaVersion, StatementDate: date,
		Clients: []brokerv1.ClientUpsert{}, Accounts: []brokerv1.AccountUpsert{},
		Trades: []brokerv1.TradeLine{}, Clawbacks: []brokerv1.ClawbackLine{},
	}
	for _, c := range s.Clients {
		st.Clients = append(st.Clients, c.upsert())
	}
	for _, a := range s.Accounts {
		st.Accounts = append(st.Accounts, *a)
	}
	sort.Slice(st.Clients, func(i, j int) bool { return st.Clients[i].ClientID < st.Clients[j].ClientID })
	sort.Slice(st.Accounts, func(i, j int) bool { return st.Accounts[i].AccountNumber < st.Accounts[j].AccountNumber })

	for _, t := range s.Trades {
		if t.CloseTime.UTC().Format(time.DateOnly) == date {
			st.Trades = append(st.Trades, t.TradeLine)
			st.Totals.RebateTotalUsd = st.Totals.RebateTotalUsd.Add(brokerv1.ToUsd(t.RebateAmount, t.RebateCurrency))
		}
	}
	for _, c := range s.Clawbacks {
		if c.StatementDate == date {
			st.Clawbacks = append(st.Clawbacks, c.ClawbackLine)
			st.Totals.ClawbackTotalUsd = st.Totals.ClawbackTotalUsd.Add(brokerv1.ToUsd(c.Amount, c.Currency))
		}
	}
	st.Totals.TradeCount, st.Totals.ClawbackCount = len(st.Trades), len(st.Clawbacks)
	return st, nil
}

func (c Client) upsert() brokerv1.ClientUpsert {
	return brokerv1.ClientUpsert{ClientID: c.ClientID, IsPartner: c.IsPartner, PartnerCode: c.PartnerCode}
}
