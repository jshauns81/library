package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Approve's steps. Each looks at what is there before it makes anything, so
// running it again after it passed, after it failed half way or after the
// hub restarted makes nothing twice. A step ends done, failed with a code
// of the hub's own (never what a Service said), or waiting for the Admin's
// choice. The steps run in order and stop at the first that is not done.

// joinStep is one step: its name in the hub's records, what the page calls
// it, and what it does.
type joinStep struct {
	id, say string
	run     func(h *Server, ctx context.Context, record store.ReaderRecord) (state, detail string)
}

// buildSteps lists the steps for the Services this hub has an admin for.
// The sign-in is switched on last. Until then the person cannot sign in to
// anything, so a step that stops at an account a Service already holds
// under their name leaves that account out of their reach whatever the
// Admin answers. An Approve begun when the sign-in came first has that step
// done already and goes on with the rest.
func (j *joinHub) buildSteps() []joinStep {
	var steps []joinStep
	if j.abs != nil {
		steps = append(steps, joinStep{"abs_user", "Audiobookshelf user", (*Server).joinABSUser})
		if j.audioRoot != "" {
			steps = append(steps, joinStep{"abs_library", "Personal library, audiobooks", (*Server).joinABSLibrary})
		}
		steps = append(steps, joinStep{"abs_key", "Audiobookshelf key", (*Server).joinABSKey})
	}
	if j.grimmory != nil {
		steps = append(steps, joinStep{"grimmory_user", "Grimmory user", (*Server).joinGrimmoryUser})
		if j.ebookRoot != "" {
			steps = append(steps, joinStep{"grimmory_library", "Personal library, ebooks", (*Server).joinGrimmoryLibrary})
		}
		steps = append(steps, joinStep{"sync_login", "E-reader sync", (*Server).joinSyncLogin})
	}
	if j.bridge != nil {
		steps = append(steps, joinStep{"bridge", "BookBridge reader", (*Server).joinBridge})
	}
	return append(steps, joinStep{"sign_on", "Sign-in switched on", (*Server).joinSignOn}, joinStep{"ready", "Ready", (*Server).joinReady})
}

// joinRun runs every step of one Reader that is not done, in order, and
// stops at the first that fails or waits for a choice. Each step that runs
// leaves one line in the record, under the Admin whose request started it.
func (h *Server) joinRun(ctx context.Context, admin, name string) {
	j := h.join
	j.work.Lock()
	defer j.work.Unlock()
	for _, step := range j.steps {
		if ctx.Err() != nil {
			return
		}
		record, err := h.db.ReaderRecord(ctx, name)
		if err != nil || record.State != store.ReaderApproving && record.State != store.ReaderReady {
			return
		}
		kept, err := h.db.ReaderSteps(ctx, name)
		if err != nil {
			poll.LogFailure("join: read a Reader's steps", err)
			return
		}
		if kept[step.id].State == store.StepDone {
			continue
		}
		state, detail := step.run(h, ctx, record)
		// A step may have made an account: the page reads the Services again.
		j.joinForget()
		if ctx.Err() != nil {
			// The hub is stopping. The step is left as it was and runs again at the next start.
			return
		}
		at, outcome := j.now(), state
		if state == store.StepFailed {
			outcome += ":" + detail
		}
		err = h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: step.id, State: state, Detail: detail, UpdatedAt: at}, true)
		if err == nil {
			err = h.db.LogProvisioning(ctx, store.ProvisioningEntry{At: at, Admin: admin, Reader: name, Step: step.id, Outcome: outcome})
		}
		if err != nil {
			poll.LogFailure("join: keep how a step ended", err)
			return
		}
		// The log names the step and how it ended, never the person.
		log.Printf("join: step %s: %s", step.id, outcome)
		if state != store.StepDone {
			return
		}
	}
}

func joinDone() (string, string) { return store.StepDone, "" }

func joinFailed(code string) (string, string) { return store.StepFailed, code }

// joinFailure turns what went wrong into a failed step. A Service's refusal
// becomes its name and one of five codes; anything else is the hub's own
// trouble, which its log explains.
func joinFailure(service string, err error) (string, string) {
	var failure adapters.Failure
	if !errors.As(err, &failure) {
		poll.LogFailure("join: a step could not keep what it made", err)
		return joinFailed("hub")
	}
	code := "bad_answer"
	switch {
	case failure.Status == http.StatusUnauthorized || failure.Status == http.StatusForbidden || failure.Code == "missing_credentials":
		code = "refused"
	case failure.Status == http.StatusNotFound:
		code = "not_found"
	case failure.Status != 0:
		code = "error"
	case failure.Code == "connection_error" || failure.Code == "timeout" || failure.Code == "canceled":
		code = "no_answer"
	}
	return joinFailed(service + "." + code)
}

const (
	joinSSO   = "sso"
	joinFound = "found"
	// joinOtherAccount is how a step fails when the account it finds is not
	// the one the Admin chose to link.
	joinOtherAccount = "other_account"
	joinPrefix       = "Personal library: "
	// joinBridgeKeyPrefix starts the name of the Audiobookshelf key BookBridge is
	// given for a Reader. It is apart from the hub's own, which is made again
	// by name whenever Audiobookshelf refuses it.
	joinBridgeKeyPrefix = "book-hoard-bridge:"
)

var joinServiceNames = map[string]string{joinSSO: "The sign-on", absID: "Audiobookshelf", grimmoryID: "Grimmory", bookBridgeID: "BookBridge"}

// why says in plain words what a step that is not done is waiting for.
func (j *joinHub) why(step, state, detail string, record store.ReaderRecord) string {
	if state == store.StepChoice {
		switch step {
		case "grimmory_user":
			return "A Grimmory user with this name is there already. Link it only if it is this person's own. Linking gives it a new password that nobody types."
		case "bridge":
			return "A BookBridge reader with this name is there already. Link it only if it is this person's own. Linking gives it a new password that nobody types and new logins for the other Services."
		}
		return "An Audiobookshelf user with this name or email address is there already. Link it only if it is this person's own."
	}
	if state != store.StepFailed {
		return ""
	}
	if service, code, cut := strings.Cut(detail, "."); cut {
		name := joinServiceNames[service]
		switch code {
		case "no_answer":
			return name + " did not answer."
		case "refused":
			return name + " refused the hub's own sign-in."
		case "not_found":
			return name + " could not find what the hub asked for."
		case "error":
			return name + " answered with an error."
		}
		return name + " answered in a way the hub does not understand."
	}
	switch detail {
	case "folder_missing":
		return "Grimmory does not make the folder. Make " + j.ebookRoot + "/" + record.Reader + " where Grimmory keeps its Books, then Try again."
	case "gone":
		return "This person is no longer in the sign-on. They can ask to join again."
	case "mismatch":
		return "The sign-on names someone else under this request. Nothing was changed."
	case "no_group":
		return "The sign-on has no group named " + j.readerGroup + "."
	case "ambiguous":
		return "More than one Audiobookshelf user has this name or email address, so the hub cannot tell which one a sign-in would reach."
	case "abs_admin":
		return "The Audiobookshelf user with this name or email address is an admin there. The hub never links an admin's account, and nothing was changed. Decline, and ask the person to choose another name."
	case "grimmory_admin":
		return "The Grimmory user with this name is an admin there. The hub never links an admin's account, and nothing was changed. Decline, and ask the person to choose another name."
	case "bridge_admin":
		return "The BookBridge account with this name is not a reader's. The hub never links an admin's account, and nothing was changed. Decline, and ask the person to choose another name."
	case joinOtherAccount:
		return "The account that carries this name now is not the one you chose to link. Nothing was changed. Try again to see the account that is there now."
	case "reserved":
		return "This name is one the hub signs in to Grimmory with. It is never linked to a Reader."
	case "no_email":
		return "Grimmory needs an email address, and the sign-on gave none for this person."
	case "no_account":
		return "The step that makes this Reader's user has to pass first."
	case "no_login":
		return "The hub holds no Grimmory login for this Reader. Try again at Grimmory user first."
	case "no_service_account":
		return "Grimmory has no user named " + j.serviceAccount + ", the hub's own account."
	case "listen_off":
		return "Listen is off, so the hub cannot keep a key."
	}
	return "The hub could not keep what it made. Its log says why."
}

// joinSecret makes a password or key that nobody types.
func joinSecret() string {
	var raw [32]byte
	rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func (h *Server) joinSetOption(ctx context.Context, name, option string) error {
	return h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: option, State: store.StepDone, UpdatedAt: h.join.now()}, false)
}

// joinMayUse reports whether a step may go on with the account it found in
// a Service: the hub made it in an earlier run of the same step, or an
// Admin said to link it. An Admin's choice is for the one account the page
// named, by the Service's own id. When the account found now is another,
// other is true: the choice is forgotten, and the step fails without
// touching the account, so the Admin is asked again about the one that is
// there.
func (h *Server) joinMayUse(ctx context.Context, name, link, made, account string) (may, other bool, err error) {
	kept, err := h.db.ReaderSteps(ctx, name)
	if err != nil {
		return false, false, err
	}
	if kept[made].State == store.StepDone {
		return true, false, nil
	}
	if kept[link].State != store.StepDone {
		return false, false, nil
	}
	if account != "" && kept[link].Detail == account {
		return true, false, nil
	}
	return false, true, h.db.DeleteReaderStep(ctx, name, link)
}

// joinNotMade takes back the mark that the hub made an account, when the
// Service refused outright to make it. A call that got no answer may still
// have made one, so then the mark stays.
func (h *Server) joinNotMade(ctx context.Context, name, made string, err error) {
	if joinStatus(err) == 0 {
		return
	}
	if err := h.db.DeleteReaderStep(ctx, name, made); err != nil {
		poll.LogFailure("join: forget an account that was not made", err)
	}
}

// joinSignOn lets the person sign in and puts them in the Reader group. A
// person who is signed in already, and asked from the setup page, has
// nothing to switch on.
func (h *Server) joinSignOn(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	if record.SSOID == "" {
		return joinDone()
	}
	id, err := strconv.Atoi(record.SSOID)
	if err != nil {
		return joinFailed("mismatch")
	}
	person, err := j.sso.User(ctx, id)
	if joinStatus(err) == http.StatusNotFound {
		return joinFailed("gone")
	}
	if err != nil {
		return joinFailure(joinSSO, err)
	}
	// The record names who asked. Nobody else is switched on in their place.
	if !strings.EqualFold(person.Username, record.Reader) {
		return joinFailed("mismatch")
	}
	if !person.Active {
		if err := j.sso.Activate(ctx, id); err != nil {
			return joinFailure(joinSSO, err)
		}
	}
	group, err := j.sso.Group(ctx, j.readerGroup)
	if joinStatus(err) == http.StatusNotFound {
		return joinFailed("no_group")
	}
	if err != nil {
		return joinFailure(joinSSO, err)
	}
	if err := j.sso.AddToGroup(ctx, group, id); err != nil {
		return joinFailure(joinSSO, err)
	}
	return joinDone()
}

// joinABSUser finds or makes the Reader's Audiobookshelf user. One that is
// there already under their name or email address is theirs only when an
// Admin says so: Audiobookshelf links a sign-in to a user by email, so a
// name or address somebody chose must not hand them another person's
// account (ADR 0019). A linked user keeps what it could open.
func (h *Server) joinABSUser(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	users, err := j.abs.Users(ctx)
	if err != nil {
		return joinFailure(absID, err)
	}
	find := func(match func(adapters.ABSUser) bool) (found []adapters.ABSUser) {
		for _, user := range users {
			if match(user) {
				found = append(found, user)
			}
		}
		return found
	}
	var mine []adapters.ABSUser
	if record.ABSAccount != "" {
		mine = find(func(u adapters.ABSUser) bool { return u.ID == record.ABSAccount })
	}
	if len(mine) == 0 {
		// The name and the address are looked for together: a sign-in reaches
		// whichever user holds the address, so two users are never one choice.
		found := find(func(u adapters.ABSUser) bool {
			return strings.EqualFold(u.Username, record.Reader) || record.Email != "" && strings.EqualFold(u.Email, record.Email)
		})
		if len(found) > 1 {
			return joinFailed("ambiguous")
		}
		if len(found) == 1 {
			// An admin's account is never a Reader's, whatever an Admin answers.
			if joinABSAdmin(found[0].Type) {
				return joinFailed("abs_admin")
			}
			may, other, err := h.joinMayUse(ctx, record.Reader, joinLinkABS, joinMadeABS, found[0].ID)
			if err != nil {
				return joinFailure(absID, err)
			}
			if other {
				return joinFailed(joinOtherAccount)
			}
			if !may {
				return store.StepChoice, joinFound
			}
		}
		if len(found) == 0 {
			// From here a user of this name is one the hub made: a step that
			// stops before it can record the user finds it again without asking.
			if err := h.joinSetOption(ctx, record.Reader, joinMadeABS); err != nil {
				return joinFailure(absID, err)
			}
			if err := j.abs.CreateUser(ctx, record.Reader, record.Email, joinSecret(), !record.Young); err != nil {
				h.joinNotMade(ctx, record.Reader, joinMadeABS, err)
				return joinFailure(absID, err)
			}
			if users, err = j.abs.Users(ctx); err != nil {
				return joinFailure(absID, err)
			}
			if found = find(func(u adapters.ABSUser) bool { return strings.EqualFold(u.Username, record.Reader) }); len(found) != 1 {
				return joinFailed(absID + ".bad_answer")
			}
		}
		mine = found
	}
	user := mine[0]
	if joinABSAdmin(user.Type) {
		return joinFailed("abs_admin")
	}
	if record.Young && user.Explicit {
		user.Explicit = false
		if err := j.abs.UpdateUser(ctx, user); err != nil {
			return joinFailure(absID, err)
		}
	}
	if _, err := h.joinUpdate(ctx, record.Reader, func(r *store.ReaderRecord) error { r.ABSAccount = user.ID; return nil }); err != nil {
		return joinFailure(absID, err)
	}
	return joinDone()
}

// joinFolder is where one Reader's Personal library lies under a root.
func joinFolder(root, name string) string { return strings.TrimRight(root, "/") + "/" + name }

func joinSameFolder(a, b string) bool { return strings.TrimRight(a, "/") == strings.TrimRight(b, "/") }

// joinABSLibrary finds or makes the Reader's Personal library in
// Audiobookshelf, which makes the folder itself, and opens it to them.
func (h *Server) joinABSLibrary(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	if record.ABSAccount == "" {
		return joinFailed("no_account")
	}
	folder := joinFolder(j.audioRoot, record.Reader)
	libraries, err := j.abs.Libraries(ctx)
	if err != nil {
		return joinFailure(absID, err)
	}
	at := slices.IndexFunc(libraries, func(l adapters.ABSLibrary) bool { return record.ABSLibrary != "" && l.ID == record.ABSLibrary })
	if at < 0 {
		at = slices.IndexFunc(libraries, func(l adapters.ABSLibrary) bool { return len(l.Folders) == 1 && joinSameFolder(l.Folders[0], folder) })
	}
	var library adapters.ABSLibrary
	if at >= 0 {
		library = libraries[at]
	} else if library, err = j.abs.CreateLibrary(ctx, joinPrefix+record.Reader, folder); err != nil {
		return joinFailure(absID, err)
	}
	if _, err := h.joinUpdate(ctx, record.Reader, func(r *store.ReaderRecord) error { r.ABSLibrary = library.ID; return nil }); err != nil {
		return joinFailure(absID, err)
	}
	users, err := j.abs.Users(ctx)
	if err != nil {
		return joinFailure(absID, err)
	}
	who := slices.IndexFunc(users, func(u adapters.ABSUser) bool { return u.ID == record.ABSAccount })
	if who < 0 {
		return joinFailed("no_account")
	}
	if user := users[who]; !user.AllLibraries && !slices.Contains(user.Libraries, library.ID) {
		user.Libraries = append(slices.Clone(user.Libraries), library.ID)
		if err := j.abs.UpdateUser(ctx, user); err != nil {
			return joinFailure(absID, err)
		}
	}
	h.sharePass()
	return joinDone()
}

// joinABSKey makes the key the hub uses to act as the Reader in
// Audiobookshelf, unless the one it keeps still works for their user.
func (h *Server) joinABSKey(ctx context.Context, record store.ReaderRecord) (string, string) {
	l := h.listen
	if l == nil {
		return joinFailed("listen_off")
	}
	if record.ABSAccount == "" {
		return joinFailed("no_account")
	}
	// Listen makes this key too, the first time a Reader plays a Book. One at a time.
	lock := l.lock(record.Reader)
	lock.Lock()
	defer lock.Unlock()
	key, kept, err := l.stored(ctx, record.Reader)
	if err != nil {
		return joinFailure(absID, err)
	}
	if kept && key.account == record.ABSAccount {
		me, err := key.abs.Me(ctx)
		if err == nil && me.ID == record.ABSAccount {
			return joinDone()
		}
		if status := joinStatus(err); err != nil && status != http.StatusUnauthorized && status != http.StatusForbidden {
			return joinFailure(absID, err)
		}
	}
	if _, err := l.provisionABSKey(ctx, record.Reader, record.ABSAccount); err != nil {
		return joinFailure(absID, err)
	}
	return joinDone()
}

// joinGrimmoryLogin is what the hub seals to sign in to Grimmory as a Reader.
type joinGrimmoryLogin struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// joinOpenGrimmory opens the Grimmory login the hub keeps for a Reader.
func (h *Server) joinOpenGrimmory(ctx context.Context, name string) (account string, login joinGrimmoryLogin, err error) {
	account, plain, err := h.openCredential(ctx, name, grimmoryID)
	if err != nil {
		return "", joinGrimmoryLogin{}, err
	}
	if json.Unmarshal(plain, &login) != nil || login.Username == "" || login.Password == "" {
		return "", joinGrimmoryLogin{}, store.ErrNotFound
	}
	return account, login, nil
}

func (j *joinHub) isReserved(username string) bool {
	return slices.ContainsFunc(j.reserved, func(reserved string) bool { return reserved != "" && strings.EqualFold(reserved, username) })
}

// joinGrimmoryUser finds or makes the Reader's Grimmory user and keeps a
// login for it that nobody types. Grimmory links a sign-in to a user by
// username, so a user that is there already is theirs only when an Admin
// says so, and the accounts the hub itself signs in with never are.
func (h *Server) joinGrimmoryUser(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	if j.isReserved(record.Reader) {
		return joinFailed("reserved")
	}
	users, err := j.grimmory.Accounts(ctx)
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	byName := func(u adapters.GrimmoryAccount) bool { return strings.EqualFold(u.Username, record.Reader) }
	at := slices.IndexFunc(users, func(u adapters.GrimmoryAccount) bool {
		return record.GrimmoryAccount != "" && strconv.Itoa(u.ID) == record.GrimmoryAccount
	})
	if at < 0 {
		if at = slices.IndexFunc(users, byName); at >= 0 {
			// An admin's account is never a Reader's, whatever an Admin answers.
			if users[at].Admin {
				return joinFailed("grimmory_admin")
			}
			may, other, err := h.joinMayUse(ctx, record.Reader, joinLinkGrimmory, joinMadeGrimmory, strconv.Itoa(users[at].ID))
			if err != nil {
				return joinFailure(grimmoryID, err)
			}
			if other {
				return joinFailed(joinOtherAccount)
			}
			if !may {
				return store.StepChoice, joinFound
			}
		}
	}
	password := ""
	if at < 0 {
		if record.Email == "" {
			return joinFailed("no_email")
		}
		// As in Audiobookshelf: from here a user of this name is the hub's own making.
		if err := h.joinSetOption(ctx, record.Reader, joinMadeGrimmory); err != nil {
			return joinFailure(grimmoryID, err)
		}
		name := record.Name
		if name == "" {
			name = record.Reader
		}
		password = joinSecret()
		if err := j.grimmory.CreateUser(ctx, record.Reader, password, name, record.Email); err != nil {
			h.joinNotMade(ctx, record.Reader, joinMadeGrimmory, err)
			return joinFailure(grimmoryID, err)
		}
		if users, err = j.grimmory.Accounts(ctx); err != nil {
			return joinFailure(grimmoryID, err)
		}
		if at = slices.IndexFunc(users, byName); at < 0 {
			return joinFailed(grimmoryID + ".bad_answer")
		}
	}
	user := users[at]
	if j.isReserved(user.Username) {
		return joinFailed("reserved")
	}
	if user.Admin {
		return joinFailed("grimmory_admin")
	}
	account := strconv.Itoa(user.ID)
	if password == "" {
		// The login the hub keeps may still be good: then the password stays.
		if kept, login, err := h.joinOpenGrimmory(ctx, record.Reader); err == nil && kept == account {
			me, err := j.grimmory.Login(login.Username, login.Password).Account(ctx)
			if err == nil && me.ID == user.ID {
				if state, detail := h.joinOwnPassword(ctx, record.Reader, user, me, login.Password); state != store.StepDone {
					return state, detail
				}
				return h.joinKeepGrimmory(ctx, record.Reader, account)
			}
			if err != nil && joinStatus(err) != http.StatusUnauthorized {
				return joinFailure(grimmoryID, err)
			}
		}
		password = joinSecret()
		if err := j.grimmory.SetPassword(ctx, user.ID, password); err != nil {
			return joinFailure(grimmoryID, err)
		}
	}
	if err := h.joinSealGrimmory(ctx, record.Reader, user, password); err != nil {
		return joinFailure(grimmoryID, err)
	}
	// The login is kept only as one that signs in as this user.
	me, err := j.grimmory.Login(user.Username, password).Account(ctx)
	if err == nil && me.ID != user.ID {
		err = adapters.Failure{Code: "invalid_response"}
	}
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	if state, detail := h.joinOwnPassword(ctx, record.Reader, user, me, password); state != store.StepDone {
		return state, detail
	}
	return h.joinKeepGrimmory(ctx, record.Reader, account)
}

func (h *Server) joinSealGrimmory(ctx context.Context, name string, user adapters.GrimmoryAccount, password string) error {
	plain, err := json.Marshal(joinGrimmoryLogin{user.Username, password})
	if err != nil {
		return err
	}
	if err := h.sealCredential(ctx, name, grimmoryID, strconv.Itoa(user.ID), "", plain); err != nil {
		return err
	}
	// BookBridge signs in to Grimmory with this login. If it was given an
	// older one, its step runs again in the same run and gives it this one.
	if h.join.bridge == nil {
		return nil
	}
	kept, err := h.db.ReaderSteps(ctx, name)
	if err != nil || kept["bridge"].State != store.StepDone {
		return err
	}
	return h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: "bridge", State: store.StepWaiting, UpdatedAt: h.join.now()}, false)
}

// joinOwnPassword takes Grimmory's default-password mark off a user. A user
// an admin made carries the mark, and Grimmory's own sign-in page then makes
// the person choose a password, though nobody types this one. Only the user
// can take it off, by changing their own password, so the hub does that as
// them and keeps the new one. me is the user as their own sign-in sees it,
// and current the password that sign-in was made with.
//
// A Grimmory that refuses the change leaves the user as it was, mark and
// all: the step goes on, because the login the hub keeps is still good.
func (h *Server) joinOwnPassword(ctx context.Context, name string, user, me adapters.GrimmoryAccount, current string) (string, string) {
	j := h.join
	if !me.DefaultPassword {
		return joinDone()
	}
	next := joinSecret()
	if err := j.grimmory.Login(user.Username, current).ChangePassword(ctx, current, next); err != nil {
		if status := joinStatus(err); status == 0 || status == http.StatusUnauthorized {
			// No answer, or a sign-in that no longer holds: the password may have changed. The step runs again.
			return joinFailure(grimmoryID, err)
		}
		log.Print("join: Grimmory kept its default-password mark on a user")
		return joinDone()
	}
	if err := h.joinSealGrimmory(ctx, name, user, next); err != nil {
		return joinFailure(grimmoryID, err)
	}
	again, err := j.grimmory.Login(user.Username, next).Account(ctx)
	if err == nil && again.ID != user.ID {
		err = adapters.Failure{Code: "invalid_response"}
	}
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	return joinDone()
}

func (h *Server) joinKeepGrimmory(ctx context.Context, name, account string) (string, string) {
	if _, err := h.joinUpdate(ctx, name, func(r *store.ReaderRecord) error { r.GrimmoryAccount = account; return nil }); err != nil {
		return joinFailure(grimmoryID, err)
	}
	return joinDone()
}

// joinGrimmoryLibrary finds or makes the Reader's Personal library in
// Grimmory and assigns it to them and to the hub's own account. Grimmory
// makes a library on a folder that is not there and never makes the folder,
// and the hub cannot reach the disk, so the step stops until an Admin has
// made the folder.
func (h *Server) joinGrimmoryLibrary(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	if record.GrimmoryAccount == "" {
		return joinFailed("no_account")
	}
	folder := joinFolder(j.ebookRoot, record.Reader)
	folders, err := j.grimmory.Folders(ctx, j.ebookRoot)
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	// Grimmory may name each folder whole or by its last part.
	if !slices.ContainsFunc(folders, func(f string) bool { return joinSameFolder(f, folder) || strings.Trim(f, "/") == record.Reader }) {
		return joinFailed("folder_missing")
	}
	libraries, err := j.grimmory.Libraries(ctx)
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	at := slices.IndexFunc(libraries, func(l adapters.GrimmoryLibrary) bool {
		return record.GrimmoryLibrary != "" && strconv.Itoa(l.ID) == record.GrimmoryLibrary
	})
	if at < 0 {
		at = slices.IndexFunc(libraries, func(l adapters.GrimmoryLibrary) bool { return len(l.Paths) == 1 && joinSameFolder(l.Paths[0], folder) })
	}
	var library adapters.GrimmoryLibrary
	if at >= 0 {
		library = libraries[at]
	} else if library, err = j.grimmory.CreateLibrary(ctx, joinPrefix+record.Reader, folder); err != nil {
		return joinFailure(grimmoryID, err)
	}
	if _, err := h.joinUpdate(ctx, record.Reader, func(r *store.ReaderRecord) error { r.GrimmoryLibrary = strconv.Itoa(library.ID); return nil }); err != nil {
		return joinFailure(grimmoryID, err)
	}
	users, err := j.grimmory.Users(ctx)
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	// Assigning replaces the whole list, so each account keeps what it had.
	assign := func(match func(adapters.GrimmoryUser) bool, missing string) (string, string, bool) {
		at := slices.IndexFunc(users, match)
		if at < 0 {
			state, detail := joinFailed(missing)
			return state, detail, false
		}
		if user := users[at]; !slices.Contains(user.Libraries, library.ID) {
			if err := j.grimmory.Assign(ctx, user.ID, append(slices.Clone(user.Libraries), library.ID)); err != nil {
				state, detail := joinFailure(grimmoryID, err)
				return state, detail, false
			}
		}
		return "", "", true
	}
	if state, detail, ok := assign(func(u adapters.GrimmoryUser) bool { return strconv.Itoa(u.ID) == record.GrimmoryAccount }, "no_account"); !ok {
		return state, detail
	}
	if j.serviceAccount != "" {
		if state, detail, ok := assign(func(u adapters.GrimmoryUser) bool { return strings.EqualFold(u.Username, j.serviceAccount) }, "no_service_account"); !ok {
			return state, detail
		}
	}
	h.sharePass()
	return joinDone()
}

// joinBridgeLogin is what the hub seals about a Reader's BookBridge reader:
// its password, the Audiobookshelf key BookBridge was given, and the login
// the Reader's e-reader syncs with.
type joinBridgeLogin struct {
	Password   string `json:"password,omitempty"`
	ABSKeyID   string `json:"abs_key_id,omitempty"`
	KosyncUser string `json:"kosync_user,omitempty"`
	KosyncKey  string `json:"kosync_key,omitempty"`
}

func (h *Server) joinOpenBridge(ctx context.Context, name string) (joinBridgeLogin, error) {
	var login joinBridgeLogin
	_, plain, err := h.openCredential(ctx, name, bookBridgeID)
	if errors.Is(err, store.ErrNotFound) {
		return login, nil
	}
	if err == nil && json.Unmarshal(plain, &login) != nil {
		return joinBridgeLogin{}, nil
	}
	return login, err
}

func (h *Server) joinSealBridge(ctx context.Context, name string, login joinBridgeLogin) error {
	plain, err := json.Marshal(login)
	if err != nil {
		return err
	}
	return h.sealCredential(ctx, name, bookBridgeID, name, login.ABSKeyID, plain)
}

// joinSyncLogin sets, as the Reader, the login their e-reader syncs with in
// Grimmory, and switches the sync on. The login is made once and kept.
func (h *Server) joinSyncLogin(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	_, login, err := h.joinOpenGrimmory(ctx, record.Reader)
	if errors.Is(err, store.ErrNotFound) {
		return joinFailed("no_login")
	}
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	kept, err := h.joinOpenBridge(ctx, record.Reader)
	if err != nil {
		return joinFailure(grimmoryID, err)
	}
	if kept.KosyncKey == "" {
		kept.KosyncUser, kept.KosyncKey = record.Reader, joinSecret()
		if err := h.joinSealBridge(ctx, record.Reader, kept); err != nil {
			return joinFailure(grimmoryID, err)
		}
	}
	if err := j.grimmory.Login(login.Username, login.Password).SetSyncLogin(ctx, kept.KosyncUser, kept.KosyncKey); err != nil {
		return joinFailure(grimmoryID, err)
	}
	return joinDone()
}

// joinBridge makes the Reader's BookBridge reader and tells BookBridge how
// to reach Audiobookshelf and Grimmory as them. BookBridge gets an
// Audiobookshelf key of its own, made again each time the step runs.
//
// A reader that is there already under the person's name is theirs only
// when an Admin says so, as in the other Services: setting it up gives it a
// new password and new logins. One the hub holds a password for is one it
// set up before. An account that is not a reader's is never touched.
func (h *Server) joinBridge(ctx context.Context, record store.ReaderRecord) (string, string) {
	j := h.join
	kept, err := h.joinOpenBridge(ctx, record.Reader)
	if err != nil {
		return joinFailure(bookBridgeID, err)
	}
	users, err := j.bridge.Users(ctx)
	if err != nil {
		return joinFailure(bookBridgeID, err)
	}
	username := record.Reader
	at := slices.IndexFunc(users, func(u adapters.BridgeUser) bool { return strings.EqualFold(u.Username, record.Reader) })
	if at >= 0 {
		if !joinBridgeReader(users[at].Role) {
			return joinFailed("bridge_admin")
		}
		may, other, err := h.joinMayUse(ctx, record.Reader, joinLinkBridge, joinMadeBridge, strconv.Itoa(users[at].ID))
		if err != nil {
			return joinFailure(bookBridgeID, err)
		}
		if other && kept.Password == "" {
			return joinFailed(joinOtherAccount)
		}
		if !may && kept.Password == "" {
			return store.StepChoice, joinFound
		}
		username = users[at].Username
	} else if err := h.joinSetOption(ctx, record.Reader, joinMadeBridge); err != nil {
		return joinFailure(bookBridgeID, err)
	}
	if kept.Password == "" {
		kept.Password = joinSecret()
	}
	if err := j.bridge.PutUser(ctx, username, kept.Password); err != nil {
		if at < 0 {
			h.joinNotMade(ctx, record.Reader, joinMadeBridge, err)
		}
		return joinFailure(bookBridgeID, err)
	}
	fields := map[string]any{}
	if j.grimmory != nil {
		_, login, err := h.joinOpenGrimmory(ctx, record.Reader)
		if errors.Is(err, store.ErrNotFound) {
			return joinFailed("no_login")
		}
		if err != nil {
			return joinFailure(grimmoryID, err)
		}
		fields["BOOKLORE_ENABLED"], fields["BOOKLORE_USER"], fields["BOOKLORE_PASSWORD"] = true, login.Username, login.Password
	}
	minted := ""
	if j.abs != nil {
		if record.ABSAccount == "" {
			return joinFailed("no_account")
		}
		keys, err := j.abs.Keys(ctx)
		if err != nil {
			return joinFailure(absID, err)
		}
		for _, key := range keys {
			if key.Name == joinBridgeKeyPrefix+record.Reader {
				if err := j.abs.RevokeKey(ctx, key.ID); err != nil {
					return joinFailure(absID, err)
				}
			}
		}
		id, key, err := j.abs.MintKey(ctx, joinBridgeKeyPrefix+record.Reader, record.ABSAccount)
		if err != nil {
			return joinFailure(absID, err)
		}
		minted, kept.ABSKeyID = id, id
		fields["ABS_ENABLED"], fields["ABS_KEY"] = true, key
	}
	abandon := func(state, detail string) (string, string) {
		if minted != "" {
			// A key BookBridge never got, or the hub could not record, is not left behind.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
			defer cancel()
			_ = j.abs.RevokeKey(cleanup, minted)
		}
		return state, detail
	}
	if len(fields) > 0 {
		if err := j.bridge.SetIntegrations(ctx, username, fields); err != nil {
			return abandon(joinFailure(bookBridgeID, err))
		}
	}
	if err := h.joinSealBridge(ctx, record.Reader, kept); err != nil {
		return abandon(joinFailure(bookBridgeID, err))
	}
	return joinDone()
}

// joinReady opens the bookcase to the Reader and tells them.
func (h *Server) joinReady(ctx context.Context, record store.ReaderRecord) (string, string) {
	moved, err := h.joinMove(ctx, record.Reader, store.ReaderApproving, store.ReaderReady)
	if err != nil {
		return joinFailure(joinSSO, err)
	}
	if !moved {
		// Try again on a Reader who is ready already changes nothing. Anyone else is no longer being set up.
		if now, err := h.db.ReaderRecord(ctx, record.Reader); err != nil || now.State != store.ReaderReady {
			return joinFailed("hub")
		}
	}
	h.notify(ctx, store.Notice{Reader: record.Reader, Kind: "ready", Subject: record.Reader,
		Title: "Your library is ready", Body: "Find a Book or a Series on the bookcase.", URL: "/"})
	h.sharePass()
	return joinDone()
}
