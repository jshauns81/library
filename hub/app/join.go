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

// joinUpdate changes one Reader's record. Every change goes through here,
// so a step that has been talking to a Service for a while never writes
// back an old copy over what an Admin changed meanwhile.
func (h *Server) joinUpdate(ctx context.Context, name string, change func(*store.ReaderRecord) error) (store.ReaderRecord, error) {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	record, err := h.db.ReaderRecord(ctx, name)
	if err != nil {
		return store.ReaderRecord{}, err
	}
	if err := change(&record); err != nil {
		return record, err
	}
	return record, h.db.SaveReaderRecord(ctx, record)
}

// serveJoinAsk files a Join request for a signed-in person nobody set up.
func (h *Server) serveJoinAsk(w http.ResponseWriter, r *http.Request, who reader) {
	state, err := h.joinState(r.Context(), who)
	if err != nil {
		poll.LogFailure("join: read a Reader's record", err)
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
}

type joinStepView struct {
	Step   string `json:"step"`
	Say    string `json:"say"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	// Why says in plain words what a failed step or a choice is waiting for.
	Why string `json:"why,omitempty"`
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
	for _, record := range records {
		switch record.State {
		case store.ReaderAsked:
			kind := "new"
			if record.SSOID == "" {
				kind = "existing"
			}
			view.Requests = append(view.Requests, joinRequestView{record.Reader, record.Name, record.Email, record.AskedAt.UnixMilli(), kind})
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
				entry.Steps = append(entry.Steps, joinStepView{step.id, step.say, state, detail, j.why(step.id, state, detail, record)})
			}
			view.Readers = append(view.Readers, entry)
		}
	}
	view.Libraries = h.joinLibraries(ctx)
	sendJSON(w, view)
}

// joinLibraries lists the libraries of both Services for the page. It is
// kept for a minute, since the page asks every few seconds while a Reader
// is being set up. A Service that does not answer lists none.
func (h *Server) joinLibraries(ctx context.Context) []joinLibraryView {
	j := h.join
	j.mutex.Lock()
	defer j.mutex.Unlock()
	if age := j.now().Sub(j.listedAt); j.libraries != nil && age >= 0 && age < time.Minute {
		return j.libraries
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	listed := []joinLibraryView{}
	inside := func(path, root string) bool {
		return root != "" && strings.HasPrefix(strings.TrimRight(path, "/"), strings.TrimRight(root, "/")+"/")
	}
	if j.abs != nil {
		if libraries, err := j.abs.Libraries(ctx); err == nil {
			for _, library := range libraries {
				kind := "household"
				if len(library.Folders) == 1 && inside(library.Folders[0], j.audioRoot) {
					kind = "personal"
				}
				listed = append(listed, joinLibraryView{absID, library.ID, library.Name, kind})
			}
		}
	}
	if j.grimmory != nil {
		if libraries, err := j.grimmory.Libraries(ctx); err == nil {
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
	}
	j.libraries, j.listedAt = listed, j.now()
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
	if !okYoung || !okPersonal || !okABS || !okGrimmory {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	name, ok := joinName(r.PostForm.Get("reader"))
	if !ok {
		apiError(w, http.StatusConflict, "not_asked")
		return
	}
	errNotAsked := errors.New("not asked")
	record, err := h.joinUpdate(ctx, name, func(record *store.ReaderRecord) error {
		switch record.State {
		case store.ReaderAsked:
			record.State, record.DecidedAt, record.DecidedBy = store.ReaderApproving, j.now(), readerName(who)
		case store.ReaderApproving:
		default:
			return errNotAsked
		}
		if r.PostForm.Has("young") {
			record.Young = young
		}
		return nil
	})
	switch {
	case errors.Is(err, errNotAsked) || errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusConflict, "not_asked")
		return
	case err != nil:
		poll.LogFailure("join: keep an Approve", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	if err := h.joinChoices(ctx, record.Reader, r.PostForm.Has("personal"), personal, linkABS, linkGrimmory); err != nil {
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
	joinSkipped      = "skipped"
)

func (h *Server) joinChoices(ctx context.Context, name string, hasPersonal, personal, linkABS, linkGrimmory bool) error {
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
	for option, chosen := range map[string]bool{joinLinkABS: linkABS, joinLinkGrimmory: linkGrimmory} {
		if chosen {
			if err := h.db.SaveReaderStep(ctx, store.ReaderStep{Reader: name, Step: option, State: store.StepDone, UpdatedAt: at}, false); err != nil {
				return err
			}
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
	case record.State != store.ReaderAsked:
		apiError(w, http.StatusConflict, "already_approved")
		return
	}
	if id, err := strconv.Atoi(record.SSOID); err == nil && record.SSOID != "" {
		person, err := j.sso.User(ctx, id)
		waiting := err == nil && !person.Active && person.Path == j.joinPath && strings.EqualFold(person.Username, name)
		if waiting {
			err = j.sso.Remove(ctx, id)
		}
		if err != nil && joinStatus(err) != http.StatusNotFound {
			if ctx.Err() == nil {
				poll.LogFailure("join: decline a Join request", err)
			}
			apiError(w, http.StatusBadGateway, "service")
			return
		}
	}
	errMoved := errors.New("no longer asked")
	_, err = h.joinUpdate(ctx, name, func(record *store.ReaderRecord) error {
		if record.State != store.ReaderAsked {
			return errMoved
		}
		record.State, record.DecidedAt, record.DecidedBy = store.ReaderDeclined, j.now(), readerName(who)
		return nil
	})
	if errors.Is(err, errMoved) {
		apiError(w, http.StatusConflict, "already_approved")
		return
	}
	if err == nil {
		err = h.db.LogProvisioning(ctx, store.ProvisioningEntry{At: j.now(), Admin: readerName(who), Reader: name, Step: "decline", Outcome: store.StepDone})
	}
	if err != nil {
		poll.LogFailure("join: keep a Decline", err)
		apiError(w, http.StatusServiceUnavailable, "busy")
		return
	}
	log.Print("join: an Admin declined a Join request")
	w.WriteHeader(http.StatusNoContent)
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
