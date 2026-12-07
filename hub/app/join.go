package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// How a Join request reaches the hub, and what an Admin can do with one.

// joinLook asks the sign-on who is waiting to join and files each new
// person as a Join request. It changes nothing in the sign-on.
func (h *Server) joinLook(ctx context.Context) error {
	j := h.join
	pending, err := j.sso.Pending(ctx, j.joinPath)
	j.mutex.Lock()
	j.lookedAt, j.lookFailed = j.now(), err != nil
	j.mutex.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			poll.LogFailure("join: read Join requests from the sign-on", err)
		}
		return err
	}
	for _, person := range pending {
		// A name that could not be a folder is never put in front of an Admin.
		name, ok := joinName(person.Username)
		if !ok {
			continue
		}
		request := store.ReaderRecord{Reader: name, Name: person.Name, Email: person.Email, SSOID: strconv.Itoa(person.ID)}
		if _, err := h.joinFile(ctx, request); err != nil {
			poll.LogFailure("join: keep a Join request", err)
			return err
		}
	}
	return nil
}

// joinFile keeps a Join request and tells the Admins, unless the hub
// already has a record of the person. It reports whether it kept one. A
// person an Admin declined who then asked again on the sign-on's page, and
// so is a new person there, is filed afresh.
func (h *Server) joinFile(ctx context.Context, request store.ReaderRecord) (bool, error) {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	kept, err := h.db.ReaderRecord(ctx, request.Reader)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return false, err
	case kept.State == store.ReaderDeclined && request.SSOID != "" && request.SSOID != kept.SSOID:
		if err := h.db.DeleteReaderSteps(ctx, request.Reader); err != nil {
			return false, err
		}
	default:
		return false, nil
	}
	if request.Name == "" {
		request.Name = request.Reader
	}
	request.State, request.AskedAt = store.ReaderAsked, j.now()
	if err := h.db.SaveReaderRecord(ctx, request); err != nil {
		return false, err
	}
	subject := request.Reader
	if request.SSOID != "" {
		subject += ":" + request.SSOID
	}
	h.notify(ctx, store.Notice{Reader: store.NoticeAdmins, Kind: "join_request", Subject: subject,
		Title: request.Name + " asks to join", Body: "Open Readers to Approve or decline.", URL: "/readers"})
	log.Print("join: a Join request arrived")
	return true, nil
}

// joinUpdate changes what the hub keeps about one Reader, and never where
// they stand: that moves only through joinMove and joinDecide. Every change
// goes through here, so a step that has been talking to a Service for a
// while never writes back an old copy over what an Admin changed meanwhile.
func (h *Server) joinUpdate(ctx context.Context, name string, change func(*store.ReaderRecord) error) (store.ReaderRecord, error) {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	record, err := h.db.ReaderRecord(ctx, name)
	if err != nil {
		return store.ReaderRecord{}, err
	}
	state := record.State
	if err := change(&record); err != nil {
		return record, err
	}
	record.State = state
	return record, h.db.SaveReaderRecord(ctx, record)
}

// joinMove moves a Reader from one state to another, and reports whether
// it did. The store does it in one statement, so of an Approve and a Decline
// that answer the same request only one takes effect.
func (h *Server) joinMove(ctx context.Context, name, from, to string) (bool, error) {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return h.db.MoveReader(ctx, name, from, to)
}

// joinDecide is joinMove for an Admin's answer, kept with their name and the time.
func (h *Server) joinDecide(ctx context.Context, name, from, to string, at time.Time, by string) (bool, error) {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return h.db.DecideReader(ctx, name, from, to, at, by)
}

// serveJoinAsk files a Join request for a signed-in person nobody set up.
func (h *Server) serveJoinAsk(w http.ResponseWriter, r *http.Request, who reader) {
	state, err := h.joinState(r.Context(), who)
	if err != nil {
		// While the hub cannot tell a Reader from a stranger it files no request for either.
		if !errors.Is(err, errJoinUnknown) {
			poll.LogFailure("join: read a Reader's record", err)
		}
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	if state != joinNone {
		apiError(w, http.StatusConflict, "already_asked")
		return
	}
	name, ok := joinName(who.Username)
	if !ok {
		apiError(w, http.StatusUnprocessableEntity, "bad_name")
		return
	}
	filed, err := h.joinFile(r.Context(), store.ReaderRecord{Reader: name, Name: strings.TrimSpace(who.Name), Email: strings.TrimSpace(who.Email)})
	if err != nil {
		poll.LogFailure("join: keep a Join request", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	if !filed {
		apiError(w, http.StatusConflict, "already_asked")
		return
	}
	// The setup page asks with a plain form; the browser is sent back to the page, which now says an Admin has been told.
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Location", "/")
		w.WriteHeader(http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type joinRequestView struct {
	Reader string `json:"reader"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	// Asked is when the hub first saw the request, in milliseconds since the epoch.
	Asked int64 `json:"asked"`
	// Kind is "new" for a person waiting in the sign-on, "existing" for one who is signed in already.
	Kind string `json:"kind"`
	// Found is every account a Service already holds under this person's
	// username or email address. Their sign-in would reach it once it is on.
	Found []joinFoundView `json:"found"`
	// Unchecked names the Services the hub could not ask just now.
	Unchecked []string `json:"unchecked"`
}

type joinStepView struct {
	Step   string `json:"step"`
	Say    string `json:"say"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	// Why says in plain words what a failed step or a choice is waiting for.
	Why string `json:"why,omitempty"`
	// Target is the account a step that waits for a choice would link.
	Target *joinFoundView `json:"target,omitempty"`
}

type joinReaderView struct {
	Reader string         `json:"reader"`
	Name   string         `json:"name"`
	State  string         `json:"state"`
	Young  bool           `json:"young"`
	Steps  []joinStepView `json:"steps"`
	// Shared is filled by the page from /api/share, which Sharing owns.
	Shared []struct{} `json:"shared"`
}

type joinLibraryView struct {
	Source string `json:"source"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	// Kind is "household", "personal" or "share".
	Kind string `json:"kind"`
}

// serveReadersList answers /api/readers: the Join requests, the Readers the
// hub set up or is setting up with each step, and the libraries there are.
func (h *Server) serveReadersList(w http.ResponseWriter, r *http.Request, who reader) {
	j, ctx := h.join, r.Context()
	j.mutex.Lock()
	fresh := j.now().Sub(j.lookedAt) < joinLookFor && !j.now().Before(j.lookedAt)
	j.mutex.Unlock()
	if !fresh {
		look, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = h.joinLook(look) // said on the page; the requests already kept are listed either way
		cancel()
	}
	records, err := h.db.ReaderRecords(ctx)
	if err != nil {
		poll.LogFailure("join: read the Readers", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	view := struct {
		CSRF      string            `json:"csrf"`
		SignOn    string            `json:"sign_on"`
		Requests  []joinRequestView `json:"requests"`
		Readers   []joinReaderView  `json:"readers"`
		Libraries []joinLibraryView `json:"libraries"`
	}{CSRF: h.csrfToken(who), SignOn: "ok", Requests: []joinRequestView{}, Readers: []joinReaderView{}}
	j.mutex.Lock()
	if j.lookFailed {
		view.SignOn = "failed"
	}
	j.mutex.Unlock()
	// The Services are asked who they hold only when a row has to say so: a
	// Join request, or a step that waits for an Admin to link an account.
	var listed map[string][]joinAccount
	var unchecked []string
	asked := false
	accounts := func() map[string][]joinAccount {
		if !asked {
			listed, unchecked = h.joinAccounts(ctx)
			asked = true
		}
		return listed
	}
	for _, record := range records {
		switch record.State {
		case store.ReaderAsked:
			kind := "new"
			if record.SSOID == "" {
				kind = "existing"
			}
			found := j.joinRequestFound(accounts(), record)
			view.Requests = append(view.Requests, joinRequestView{Reader: record.Reader, Name: record.Name, Email: record.Email,
				Asked: record.AskedAt.UnixMilli(), Kind: kind, Found: found, Unchecked: append([]string{}, unchecked...)})
		case store.ReaderApproving, store.ReaderReady:
			kept, err := h.db.ReaderSteps(ctx, record.Reader)
			if err != nil {
				poll.LogFailure("join: read a Reader's steps", err)
				apiError(w, http.StatusServiceUnavailable, "busy")
				return
			}
			entry := joinReaderView{Reader: record.Reader, Name: record.Name, State: record.State, Young: record.Young, Shared: []struct{}{}}
			for _, step := range j.steps {
				state, detail := kept[step.id].State, kept[step.id].Detail
				if state == "" {
					state = store.StepWaiting
				}
				line := joinStepView{Step: step.id, Say: step.say, State: state, Detail: detail, Why: j.why(step.id, state, detail, record)}
				if state == store.StepChoice {
					line.Target = joinTarget(accounts(), step.id, record)
				}
				entry.Steps = append(entry.Steps, line)
			}
			view.Readers = append(view.Readers, entry)
		}
	}
	view.Libraries = h.joinLibraries(ctx)
	sendJSON(w, view)
}

// joinLibraries lists the libraries of both Services for the page. A full
// list is kept for a minute, since the page asks every few seconds while a
// Reader is being set up. A Service that does not answer lists none, and
// that short list is not kept: the next look asks again. The Services are
// asked without the hub's lock held, so a slow one holds nothing else up.
func (h *Server) joinLibraries(ctx context.Context) []joinLibraryView {
	j := h.join
	j.mutex.Lock()
	kept, age := j.libraries, j.now().Sub(j.listedAt)
	j.mutex.Unlock()
	if kept != nil && age >= 0 && age < time.Minute {
		return kept
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	listed, whole := []joinLibraryView{}, true
	inside := func(path, root string) bool {
		return root != "" && strings.HasPrefix(strings.TrimRight(path, "/"), strings.TrimRight(root, "/")+"/")
	}
	if j.abs != nil {
		libraries, err := j.abs.Libraries(ctx)
		whole = whole && err == nil
		for _, library := range libraries {
			kind := "household"
			if len(library.Folders) == 1 && inside(library.Folders[0], j.audioRoot) {
				kind = "personal"
			}
			listed = append(listed, joinLibraryView{absID, library.ID, library.Name, kind})
		}
	}
	if j.grimmory != nil {
		libraries, err := j.grimmory.Libraries(ctx)
		whole = whole && err == nil
		for _, library := range libraries {
			kind := "household"
			switch {
			case len(library.Paths) == 1 && inside(library.Paths[0], j.ebookRoot):
				kind = "personal"
			case len(library.Paths) == 1:
				// A Share library is one folder inside another library's folder (ADR 0023).
				for _, other := range libraries {
					for _, path := range other.Paths {
						if other.ID != library.ID && inside(library.Paths[0], path) {
							kind = "share"
						}
					}
				}
			}
			listed = append(listed, joinLibraryView{grimmoryID, strconv.Itoa(library.ID), library.Name, kind})
		}
	}
	if whole {
		j.mutex.Lock()
		j.libraries, j.listedAt = listed, j.now()
		j.mutex.Unlock()
	}
	return listed
}

// serveApprove starts, or goes on with, setting a person up as a Reader.
// The same request carries the Admin's choices: whether the Reader is
// young, whether they get a Personal library, and whether an account a
// Service already holds under their name is theirs to be linked.
func (h *Server) serveApprove(w http.ResponseWriter, r *http.Request, who reader) {
	j, ctx := h.join, r.Context()
	young, okYoung := joinFlag(r, "young", false)
	personal, okPersonal := joinFlag(r, "personal", true)
	linkABS, okABS := joinFlag(r, "link_abs", false)
	linkGrimmory, okGrimmory := joinFlag(r, "link_grimmory", false)
	linkBridge, okBridge := joinFlag(r, "link_bridge", false)
	if !okYoung || !okPersonal || !okABS || !okGrimmory || !okBridge {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	name, ok := joinName(r.PostForm.Get("reader"))
	if !ok {
		apiError(w, http.StatusConflict, "not_asked")
		return
	}
	// A choice to link names the account the page showed the Admin, by the
	// Service's own id. A choice that names none is not kept.
	links := map[string]string{}
	for option, chosen := range map[string]bool{joinLinkABS: linkABS, joinLinkGrimmory: linkGrimmory, joinLinkBridge: linkBridge} {
		if !chosen {
			continue
		}
		account := r.PostForm.Get(strings.TrimPrefix(option, "option:") + "_account")
		if account == "" || len(account) > 80 {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		links[option] = account
	}
	// A request that is still asked becomes an Approve here, once. One that
	// is being set up already goes on, and any other was answered otherwise.
	_, err := h.joinDecide(ctx, name, store.ReaderAsked, store.ReaderApproving, j.now(), readerName(who))
	errNotAsked := errors.New("not asked")
	var record store.ReaderRecord
	if err == nil {
		record, err = h.joinUpdate(ctx, name, func(record *store.ReaderRecord) error {
			if record.State != store.ReaderApproving {
				return errNotAsked
			}
			if r.PostForm.Has("young") {
				record.Young = young
			}
			return nil
		})
	}
	switch {
	case errors.Is(err, errNotAsked) || errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusConflict, "not_asked")
		return
	case err != nil:
		poll.LogFailure("join: keep an Approve", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	if err := h.joinChoices(ctx, record.Reader, r.PostForm.Has("personal"), personal, links); err != nil {
		poll.LogFailure("join: keep an Admin's choices", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	admin := readerName(who)
	h.background(func() { h.joinRun(h.runContext(), admin, name) })
	joinAccepted(w, record.State)
}

// joinAccepted answers a request whose work goes on after the answer.
func joinAccepted(w http.ResponseWriter, state string) {
	body, _ := json.Marshal(struct {
		State string `json:"state"`
	}{state})
	send(w, http.StatusAccepted, "application/json", body)
}

// The Admin's choices are kept beside the steps, so a hub that restarts in
// the middle of an Approve goes on as the Admin asked.
const (
	joinLinkABS      = "option:link_abs"
	joinLinkGrimmory = "option:link_grimmory"
	joinLinkBridge   = "option:link_bridge"
	joinSkipped      = "skipped"
)

// Beside the choices the hub keeps which accounts it made itself. Those are
// the ones a Decline takes away again; an account an Admin linked is not.
const (
	joinMadeABS      = "made:abs_user"
	joinMadeGrimmory = "made:grimmory_user"
	joinMadeBridge   = "made:bridge"
)

func (h *Server) joinChoices(ctx context.Context, name string, hasPersonal, personal bool, links map[string]string) error {
	j := h.join
	kept, err := h.db.ReaderSteps(ctx, name)
	if err != nil {
		return err
	}
	at := j.now()
	if hasPersonal {
		for _, step := range []string{"abs_library", "grimmory_library"} {
			was := kept[step]
			switch {
			case !personal && was.State != store.StepDone:
				err = h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: step, State: store.StepDone, Detail: joinSkipped, UpdatedAt: at}, false)
			case personal && was.State == store.StepDone && was.Detail == joinSkipped:
				err = h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: step, State: store.StepWaiting, UpdatedAt: at}, false)
			}
			if err != nil {
				return err
			}
		}
	}
	for option, account := range links {
		if err := h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: option, State: store.StepDone, Detail: account, UpdatedAt: at}, false); err != nil {
			return err
		}
	}
	return nil
}

// serveRetry runs one step again, and every step after it that is not done.
func (h *Server) serveRetry(w http.ResponseWriter, r *http.Request, who reader) {
	j, ctx := h.join, r.Context()
	name, ok := joinName(r.PostForm.Get("reader"))
	step := r.PostForm.Get("step")
	known := false
	for _, one := range j.steps {
		known = known || one.id == step
	}
	if !ok || !known {
		apiError(w, http.StatusNotFound, "not_found")
		return
	}
	record, err := h.db.ReaderRecord(ctx, name)
	if errors.Is(err, store.ErrNotFound) || err == nil && record.State != store.ReaderApproving && record.State != store.ReaderReady {
		apiError(w, http.StatusNotFound, "not_found")
		return
	}
	if err == nil {
		err = h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: step, State: store.StepWaiting, UpdatedAt: j.now()}, false)
	}
	if err != nil {
		poll.LogFailure("join: keep a Try again", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	admin := readerName(who)
	h.background(func() { h.joinRun(h.runContext(), admin, name) })
	joinAccepted(w, record.State)
}

// serveDecline turns a Join request down. The person the request made in
// the sign-on is removed, and only that person: one who cannot sign in yet,
// still filed where Join requests are filed, under the name that asked.
// Anyone else is left as they are. Nothing was made for them in a Service.
func (h *Server) serveDecline(w http.ResponseWriter, r *http.Request, who reader) {
	j, ctx := h.join, r.Context()
	name, ok := joinName(r.PostForm.Get("reader"))
	if !ok {
		apiError(w, http.StatusNotFound, "not_found")
		return
	}
	record, err := h.db.ReaderRecord(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusNotFound, "not_found")
		return
	case err != nil:
		poll.LogFailure("join: read a Reader's record", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	case record.State == store.ReaderDeclined:
		w.WriteHeader(http.StatusNoContent)
		return
	case record.State == store.ReaderReady:
		apiError(w, http.StatusConflict, "already_ready")
		return
	}
	admin := readerName(who)
	var failed error
	if record.State == store.ReaderApproving {
		failed = h.joinDeclineApproving(ctx, name, admin)
	} else {
		failed = h.joinDeclineAsked(ctx, record, admin)
	}
	var refusal joinRefusal
	switch {
	case errors.As(failed, &refusal):
		apiError(w, http.StatusConflict, string(refusal))
		return
	case failed != nil && joinStatus(failed) == 0 && !joinNoAnswer(failed):
		poll.LogFailure("join: keep a Decline", failed)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	case failed != nil:
		if ctx.Err() == nil {
			poll.LogFailure("join: decline a Join request", failed)
		}
		// A request nobody answered is as it was. An Approve that was being
		// undone may be part undone, and Decline is pressed again.
		code := "service"
		if record.State == store.ReaderApproving {
			code = "unfinished"
		}
		apiError(w, http.StatusBadGateway, code)
		return
	}
	if err := h.db.LogProvisioning(ctx, store.ProvisioningEntry{At: j.now(), Admin: admin, Reader: name, Step: "decline", Outcome: store.StepDone}); err != nil {
		poll.LogFailure("join: keep a Decline", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	log.Print("join: an Admin declined a Join request")
	w.WriteHeader(http.StatusNoContent)
}

// joinRefusal is why a Decline was not carried out, as the page is told it.
type joinRefusal string

func (r joinRefusal) Error() string { return string(r) }

// joinNoAnswer reports whether a failure is a Service or the sign-on not
// answering, rather than the hub's own trouble.
func joinNoAnswer(err error) bool {
	var failure adapters.Failure
	return errors.As(err, &failure)
}

// joinDeclineAsked declines a request nobody has answered. The record moves
// first, in one statement, and the person is removed from the sign-on only
// by the request that moved it: an Approve that got there first keeps its
// person. When the sign-on does not answer, the request is put back as it was.
func (h *Server) joinDeclineAsked(ctx context.Context, record store.ReaderRecord, admin string) error {
	j := h.join
	moved, err := h.joinDecide(ctx, record.Reader, store.ReaderAsked, store.ReaderDeclined, j.now(), admin)
	if err != nil {
		return err
	}
	if !moved {
		now, err := h.db.ReaderRecord(ctx, record.Reader)
		if err != nil {
			return err
		}
		if now.State == store.ReaderDeclined {
			return nil
		}
		return joinRefusal("already_approved")
	}
	if err := h.joinRemovePerson(ctx, record, false); err != nil {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
		defer cancel()
		if _, undo := h.joinDecide(back, record.Reader, store.ReaderDeclined, store.ReaderAsked, time.Time{}, ""); undo != nil {
			poll.LogFailure("join: put a Join request back", undo)
		}
		return err
	}
	return nil
}

// joinRemovePerson removes from the sign-on the person a Join request made
// there, and only that person: one who cannot sign in, still filed where
// Join requests are filed, under the name that asked. switchedOn says the
// hub itself let them sign in, during an Approve that is now declined; the
// hub takes that back first. Anyone else is left as they are, and a person
// who is gone already is no trouble.
func (h *Server) joinRemovePerson(ctx context.Context, record store.ReaderRecord, switchedOn bool) error {
	j := h.join
	id, err := strconv.Atoi(record.SSOID)
	if err != nil || record.SSOID == "" {
		return nil
	}
	person, err := j.sso.User(ctx, id)
	if joinStatus(err) == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if person.Path != j.joinPath || !strings.EqualFold(person.Username, record.Reader) {
		return nil
	}
	if person.Active && switchedOn {
		if err := j.sso.Deactivate(ctx, id); err != nil {
			return err
		}
		person.Active = false
	}
	if person.Active {
		return nil
	}
	return j.sso.Remove(ctx, id)
}

// joinDeclineApproving declines a person whose Approve has stopped at a step
// that failed or waits for a choice, and undoes what the hub itself made
// for them. It waits for a step that is running, and refuses while more
// steps are still to run by themselves.
func (h *Server) joinDeclineApproving(ctx context.Context, name, admin string) error {
	j := h.join
	j.work.Lock()
	defer j.work.Unlock()
	record, err := h.db.ReaderRecord(ctx, name)
	if err != nil {
		return err
	}
	switch record.State {
	case store.ReaderDeclined:
		return nil
	case store.ReaderReady:
		return joinRefusal("already_ready")
	case store.ReaderAsked:
		return joinRefusal("not_found")
	}
	kept, err := h.db.ReaderSteps(ctx, name)
	if err != nil {
		return err
	}
	if !j.joinStopped(kept) {
		return joinRefusal("running")
	}
	if err := h.joinUndo(ctx, record, kept); err != nil {
		return err
	}
	if _, err := h.joinDecide(ctx, name, store.ReaderApproving, store.ReaderDeclined, j.now(), admin); err != nil {
		return err
	}
	return nil
}

// joinUndo takes away what the hub made for a person whose Approve is
// declined: their sign-in if the hub switched it on, the Audiobookshelf keys
// it made, the users it made in Audiobookshelf and Grimmory, and the logins
// it keeps. An account an Admin linked was there before and stays, and so
// does a Personal library, which a later Approve finds again by its folder.
// Every part can be done again, so a Decline that stopped half way is
// pressed again.
func (h *Server) joinUndo(ctx context.Context, record store.ReaderRecord, kept map[string]store.ReaderStep) error {
	j := h.join
	defer j.joinForget()
	// The sign-in first: from here the person reaches nothing.
	if err := h.joinRemovePerson(ctx, record, kept["sign_on"].State == store.StepDone); err != nil {
		return err
	}
	if j.abs != nil && (kept["abs_key"].Attempts > 0 || kept["bridge"].Attempts > 0) {
		keys, err := j.abs.Keys(ctx)
		if err != nil {
			return err
		}
		for _, key := range keys {
			if key.Name == listenKeyPrefix+record.Reader || key.Name == joinBridgeKeyPrefix+record.Reader {
				if err := j.abs.RevokeKey(ctx, key.ID); err != nil {
					return err
				}
			}
		}
	}
	if j.abs != nil && record.ABSAccount != "" && kept[joinMadeABS].State == store.StepDone {
		if err := j.abs.DeleteUser(ctx, record.ABSAccount); err != nil {
			return err
		}
	}
	if id, err := strconv.Atoi(record.GrimmoryAccount); j.grimmory != nil && err == nil && kept[joinMadeGrimmory].State == store.StepDone {
		if err := j.grimmory.DeleteUser(ctx, id); err != nil {
			return err
		}
	}
	// BookBridge has no call the hub knows to remove a reader. The one the
	// hub made stays there, with logins that no longer work, and the hub keeps
	// its password, so a later Approve of the same name sets it up again
	// without asking whose it is.
	forget := []string{absID, grimmoryID}
	if kept[joinMadeBridge].State != store.StepDone {
		forget = append(forget, bookBridgeID)
	}
	for _, service := range forget {
		if err := h.db.DeleteReaderCredential(ctx, record.Reader, service); err != nil {
			return err
		}
	}
	_, err := h.joinUpdate(ctx, record.Reader, func(r *store.ReaderRecord) error {
		if kept[joinMadeABS].State == store.StepDone {
			r.ABSAccount = ""
		}
		if kept[joinMadeGrimmory].State == store.StepDone {
			r.GrimmoryAccount = ""
		}
		return nil
	})
	return err
}

// serveYoung marks a Reader as young, or takes the mark away. A young
// Reader is not shown explicit Books in Audiobookshelf. Grimmory has no such
// mark: there the limit is what is Shared with them.
func (h *Server) serveYoung(w http.ResponseWriter, r *http.Request, who reader) {
	j, ctx := h.join, r.Context()
	young, ok := joinFlag(r, "young", false)
	if !ok || !r.PostForm.Has("young") {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	name, ok := joinName(r.PostForm.Get("reader"))
	record, err := store.ReaderRecord{}, error(store.ErrNotFound)
	if ok {
		record, err = h.db.ReaderRecord(ctx, name)
	}
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && record.State == store.ReaderDeclined:
		apiError(w, http.StatusNotFound, "not_found")
		return
	case err != nil:
		poll.LogFailure("join: read a Reader's record", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	if record.ABSAccount != "" && j.abs != nil {
		// Audiobookshelf first: the mark is kept only once it holds.
		if err := joinExplicit(ctx, j.abs, record.ABSAccount, !young); err != nil {
			if ctx.Err() == nil {
				poll.LogFailure("join: mark a young Reader", err)
			}
			apiError(w, http.StatusBadGateway, "service")
			return
		}
	}
	if _, err := h.joinUpdate(ctx, name, func(record *store.ReaderRecord) error { record.Young = young; return nil }); err != nil {
		poll.LogFailure("join: keep a young Reader's mark", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	// What is here for them changes with the mark: an explicit Book that is Shared.
	h.sharePass()
	w.WriteHeader(http.StatusNoContent)
}

// joinExplicit sets whether an Audiobookshelf user is shown explicit Books,
// and changes nothing else about what they may open.
func joinExplicit(ctx context.Context, abs *adapters.Audiobookshelf, account string, explicit bool) error {
	users, err := abs.Users(ctx)
	if err != nil {
		return err
	}
	for _, user := range users {
		if user.ID != account {
			continue
		}
		if user.Explicit == explicit {
			return nil
		}
		user.Explicit = explicit
		return abs.UpdateUser(ctx, user)
	}
	return adapters.Failure{Code: "not_found", Status: http.StatusNotFound}
}

// joinStatus is the HTTP status a Service refused a call with, or 0.
func joinStatus(err error) int {
	var failure adapters.Failure
	if errors.As(err, &failure) {
		return failure.Status
	}
	return 0
}

// joinResume goes on with every Approve that was under way when the hub
// last stopped. One that waits for an Admin, at a failed step or a choice,
// goes on waiting.
func (h *Server) joinResume(ctx context.Context) {
	records, err := h.db.ReaderRecords(ctx)
	if err != nil {
		poll.LogFailure("join: read the Readers", err)
		return
	}
	for _, record := range records {
		if record.State != store.ReaderApproving {
			continue
		}
		kept, err := h.db.ReaderSteps(ctx, record.Reader)
		if err != nil {
			poll.LogFailure("join: read a Reader's steps", err)
			return
		}
		waits := false
		for _, step := range h.join.steps {
			waits = waits || kept[step.id].State == store.StepFailed || kept[step.id].State == store.StepChoice
		}
		if !waits {
			h.joinRun(ctx, record.DecidedBy, record.Reader)
		}
	}
}
