package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// Who the Services already hold. Audiobookshelf links a sign-in to a user by
// email address and Grimmory by username (ADR 0019), so a person who asks to
// join under a name or an address a Service already holds would be signed in
// as that account the moment their sign-in is switched on. The Readers page
// therefore shows an Admin every such account before Approve, and names the
// one a step would link before the Admin says to link it.

// joinAccount is one account a Service holds, with what the page needs to name it.
type joinAccount struct {
	ID, Username, Email, Kind string
	// Linkable is false for an account the hub never links to a Reader: an
	// admin's, or one the hub itself signs in with.
	Linkable bool
}

// joinListed is the accounts of one Service and when the hub read them.
type joinListed struct {
	at       time.Time
	accounts []joinAccount
}

// joinAccountsFor is how long the page trusts what a Service last listed.
const joinAccountsFor = 30 * time.Second

// joinOwnAccount is the kind the page shows for an account the hub signs in with.
const joinOwnAccount = "the hub's own account"

// joinABSAdmin reports whether an Audiobookshelf user type is an admin's.
func joinABSAdmin(kind string) bool {
	return strings.EqualFold(kind, "admin") || strings.EqualFold(kind, "root")
}

// joinBridgeReader reports whether a BookBridge role is a reader's. Any
// other role, and none, is treated as an admin's.
func joinBridgeReader(role string) bool { return strings.EqualFold(role, "user") }

// joinServices lists the Services this hub has an admin for, in the order the page names them.
func (j *joinHub) joinServices() []string {
	var services []string
	if j.abs != nil {
		services = append(services, absID)
	}
	if j.grimmory != nil {
		services = append(services, grimmoryID)
	}
	if j.bridge != nil {
		services = append(services, bookBridgeID)
	}
	return services
}

// joinFetchAccounts reads the accounts of one Service.
func (h *Server) joinFetchAccounts(ctx context.Context, service string) ([]joinAccount, error) {
	j := h.join
	accounts := []joinAccount{}
	switch service {
	case absID:
		users, err := j.abs.Users(ctx)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			accounts = append(accounts, joinAccount{user.ID, user.Username, user.Email, user.Type, !joinABSAdmin(user.Type)})
		}
	case grimmoryID:
		users, err := j.grimmory.Accounts(ctx)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			kind := "user"
			switch {
			case j.isReserved(user.Username):
				kind = joinOwnAccount
			case user.Admin:
				kind = "admin"
			}
			accounts = append(accounts, joinAccount{strconv.Itoa(user.ID), user.Username, user.Email, kind, kind == "user"})
		}
	case bookBridgeID:
		users, err := j.bridge.Users(ctx)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			accounts = append(accounts, joinAccount{strconv.Itoa(user.ID), user.Username, "", user.Role, joinBridgeReader(user.Role)})
		}
	}
	return accounts, nil
}

// joinAccounts lists the accounts of every Service the hub has an admin
// for, by Service. A Service that did not answer is left out and named in
// unchecked: a list the hub could not read is never passed off as empty,
// and never kept.
func (h *Server) joinAccounts(ctx context.Context) (listed map[string][]joinAccount, unchecked []string) {
	j := h.join
	listed = map[string][]joinAccount{}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, service := range j.joinServices() {
		j.mutex.Lock()
		kept, held := j.accounts[service]
		age := j.now().Sub(kept.at)
		j.mutex.Unlock()
		if held && age >= 0 && age < joinAccountsFor {
			listed[service] = kept.accounts
			continue
		}
		accounts, err := h.joinFetchAccounts(ctx, service)
		if err != nil {
			unchecked = append(unchecked, joinServiceNames[service])
			continue
		}
		j.mutex.Lock()
		j.accounts[service] = joinListed{j.now(), accounts}
		j.mutex.Unlock()
		listed[service] = accounts
	}
	return listed, unchecked
}

// joinForget drops what the Services were last seen to hold, for when the
// hub has just made or removed an account.
func (j *joinHub) joinForget() {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	j.accounts = map[string]joinListed{}
}

// joinMatching picks the accounts of one Service that carry a person's
// username, or their email address where byEmail says to look at it.
func joinMatching(accounts []joinAccount, record store.ReaderRecord, byEmail bool) []joinAccount {
	var found []joinAccount
	for _, account := range accounts {
		if strings.EqualFold(account.Username, record.Reader) ||
			byEmail && record.Email != "" && strings.EqualFold(account.Email, record.Email) {
			found = append(found, account)
		}
	}
	return found
}

// joinFoundView is an account a Service already holds under a person's name or email address.
type joinFoundView struct {
	// Service is the Service's name as the page says it.
	Service string `json:"service"`
	// ID is the Service's own id for the account. The page sends it back
	// with the Admin's choice to link, so the choice is for this account
	// and no other that may carry the name later.
	ID       string `json:"id,omitempty"`
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	// Kind is what the Service calls the account: user, admin, guest and so on.
	Kind string `json:"kind,omitempty"`
	// Linkable is false for an account the hub will not link to a Reader.
	Linkable bool `json:"linkable"`
}

func joinFoundIn(service string, account joinAccount) joinFoundView {
	return joinFoundView{joinServiceNames[service], account.ID, account.Username, account.Email, account.Kind, account.Linkable}
}

// joinRequestFound lists every account in any Service that carries the
// username or the email address of a person who asks to join.
func (j *joinHub) joinRequestFound(listed map[string][]joinAccount, record store.ReaderRecord) []joinFoundView {
	found := []joinFoundView{}
	for _, service := range j.joinServices() {
		for _, account := range joinMatching(listed[service], record, service != bookBridgeID) {
			found = append(found, joinFoundIn(service, account))
		}
	}
	return found
}

// joinChoiceSteps maps each step that can wait for an Admin's choice to its
// Service and to whether the step also looks for the email address.
var joinChoiceSteps = map[string]struct {
	service string
	byEmail bool
}{"abs_user": {absID, true}, "grimmory_user": {grimmoryID, false}, "bridge": {bookBridgeID, false}}

// joinTarget names the one account a step that waits for a choice would
// link, or nothing when the hub cannot tell which it is just now.
func joinTarget(listed map[string][]joinAccount, step string, record store.ReaderRecord) *joinFoundView {
	choice, ok := joinChoiceSteps[step]
	if !ok {
		return nil
	}
	found := joinMatching(listed[choice.service], record, choice.byEmail)
	if len(found) != 1 {
		return nil
	}
	target := joinFoundIn(choice.service, found[0])
	return &target
}

// joinStopped reports whether an Approve waits for an Admin: its first step
// that is not done has failed or waits for a choice.
func (j *joinHub) joinStopped(kept map[string]store.ReaderStep) bool {
	at := slices.IndexFunc(j.steps, func(step joinStep) bool { return kept[step.id].State != store.StepDone })
	return at >= 0 && (kept[j.steps[at].id].State == store.StepFailed || kept[j.steps[at].id].State == store.StepChoice)
}
