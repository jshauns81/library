package app

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Listen plays a Book's audiobook in the app's own player. The page talks
// only to the hub, and the hub calls Audiobookshelf as the Reader (ADR 0020):
// it keeps one Audiobookshelf key for each Reader, sealed in its database,
// and makes that key the first time the Reader listens.

// listenKeyPrefix starts the name of every key the hub makes, followed by
// the Reader it is for. Audiobookshelf shows the name to an Admin.
const listenKeyPrefix = "book-hoard:"

// listenMatchFor is how long the hub trusts its last look at which
// Audiobookshelf account a Reader matches before it looks again.
const listenMatchFor = 5 * time.Minute

var (
	errNoAccount     = errors.New("the Reader has no Audiobookshelf account")
	errStreamChanged = errors.New("the Book's audio files have changed")
)

// listenHub holds what the hub needs to act as the Reader for Listen.
type listenHub struct {
	db         *store.Store
	abs        *adapters.Audiobookshelf
	vault      *vault
	configPath string
	joins      *joinShelf
	now        func() time.Time
	// background runs a join after the request that asked for it has been answered.
	background func(func(context.Context))

	// streamsPerReader and streamsOverall are how many streams may be open
	// at once; stall is how long one may move no byte before it is ended.
	streamsPerReader, streamsOverall int
	stall                            time.Duration

	mutex   sync.Mutex
	locks   map[string]*sync.Mutex
	matches map[string]accountMatch
	// streams counts the open streams of each Reader; streaming is their sum.
	streams   map[string]int
	streaming int
}

// accountMatch is the account a Reader matched when the hub last looked.
type accountMatch struct {
	account string
	at      time.Time
}

// readerKey is a Reader's Audiobookshelf key, ready to use, with the sealed
// form it was opened from, the account it acts as and its id in Audiobookshelf.
type readerKey struct {
	abs     *adapters.ABSReader
	sealed  []byte
	account string
	id      string
}

// readerName is how the hub's own records name a Reader.
func readerName(who reader) string {
	return strings.ToLower(strings.TrimSpace(who.Username))
}

func (l *listenHub) lock(name string) *sync.Mutex {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.locks == nil {
		l.locks = make(map[string]*sync.Mutex)
	}
	if l.locks[name] == nil {
		l.locks[name] = new(sync.Mutex)
	}
	return l.locks[name]
}

// stored opens the key the hub already keeps for a Reader. A row that does
// not open, such as one sealed under an earlier secret, counts as none.
func (l *listenHub) stored(ctx context.Context, name string) (readerKey, bool, error) {
	row, err := l.db.ReaderCredential(ctx, name, absID)
	if errors.Is(err, store.ErrNotFound) {
		return readerKey{}, false, nil
	}
	if err != nil {
		return readerKey{}, false, err
	}
	key, err := l.vault.open(credentialAAD(name, absID, row.Account), row.Sealed)
	if err != nil {
		return readerKey{}, false, nil
	}
	return readerKey{abs: l.abs.AsReader(string(key)), sealed: row.Sealed, account: row.Account, id: row.KeyID}, true, nil
}

// matchKey names a Reader's identity as the sign-on gave it. A change to
// either part is looked up afresh.
func matchKey(who reader) string {
	return readerName(who) + "\x00" + strings.ToLower(strings.TrimSpace(who.Email))
}

// matched returns the account the Reader matched when the hub last looked,
// while that look is recent enough to trust.
func (l *listenHub) matched(who reader) (string, bool) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	match, ok := l.matches[matchKey(who)]
	if age := l.now().Sub(match.at); !ok || age < 0 || age >= listenMatchFor {
		return "", false
	}
	return match.account, true
}

// remember keeps the account a Reader matches now, or forgets the Reader
// when account is empty.
func (l *listenHub) remember(who reader, account string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if account == "" {
		delete(l.matches, matchKey(who))
		return
	}
	if l.matches == nil {
		l.matches = make(map[string]accountMatch)
	}
	l.matches[matchKey(who)] = accountMatch{account: account, at: l.now()}
}

// readerABS returns a client that calls Audiobookshelf as the Reader, making
// their key first when the hub holds none.
func (l *listenHub) readerABS(ctx context.Context, who reader) (*adapters.ABSReader, error) {
	key, err := l.key(ctx, who, nil)
	return key.abs, err
}

// key returns the Reader's key. A kept key is used only while it acts as
// the account the Reader matches now: identity mappings change and accounts
// are made again, and a key for the old account would go on working.
// refused is the sealed form of a key that Audiobookshelf has just turned
// away: that key is dropped and a new one made, unless another request has
// replaced it already.
func (l *listenHub) key(ctx context.Context, who reader, refused []byte) (readerKey, error) {
	name := readerName(who)
	if refused == nil {
		key, ok, err := l.stored(ctx, name)
		if err != nil {
			return readerKey{}, err
		}
		if account, recent := l.matched(who); ok && recent && account == key.account {
			return key, nil
		}
	}
	// One request at a time makes a Reader's key; the others wait and use it.
	lock := l.lock(name)
	lock.Lock()
	defer lock.Unlock()
	key, ok, err := l.stored(ctx, name)
	if err != nil {
		return readerKey{}, err
	}
	account, recent := l.matched(who)
	if !recent || refused != nil {
		found, err := l.account(ctx, who)
		if err != nil && !errors.Is(err, errNoAccount) {
			return readerKey{}, err
		}
		account = found.ID
		l.remember(who, account)
	}
	if ok && key.account == account && !bytes.Equal(key.sealed, refused) {
		return key, nil
	}
	if ok {
		if err := l.db.DeleteReaderCredential(ctx, name, absID); err != nil {
			return readerKey{}, err
		}
		if key.account != account {
			// Making the next key removes this one by name; with no account
			// to make one for, it is removed here. The row is gone either way.
			if err := l.abs.RevokeKey(ctx, key.id); err != nil {
				poll.LogFailure("listen: remove a key for an account the Reader no longer matches", err)
			}
			log.Print("listen: dropped a key for an account the Reader no longer matches")
		}
	}
	if account == "" {
		return readerKey{}, errNoAccount
	}
	return l.provisionABSKey(ctx, name, account)
}

// account finds the Reader's Audiobookshelf account the way the rest of the
// hub does: by alias, then username, then email, and never an ambiguous one.
func (l *listenHub) account(ctx context.Context, who reader) (adapters.ABSAccount, error) {
	cfg, err := loadConfig(l.configPath)
	if err != nil {
		return adapters.ABSAccount{}, err
	}
	accounts, err := l.abs.Accounts(ctx)
	if err != nil {
		return adapters.ABSAccount{}, err
	}
	readers := make([]adapters.Reader, len(accounts))
	for i, account := range accounts {
		readers[i] = adapters.Reader{Username: account.Username, Email: account.Email}
	}
	match := matchReader(readers, who, cfg.IdentityMappings[absID])
	for i := range readers {
		if match == &readers[i] {
			return accounts[i], nil
		}
	}
	return adapters.ABSAccount{}, errNoAccount
}

// provisionABSKey makes the key the hub uses to act as one Reader, and keeps
// it sealed. It can be repeated safely: a key left by an earlier attempt is
// removed first, and the new key is kept only once Audiobookshelf confirms
// whose it is.
func (l *listenHub) provisionABSKey(ctx context.Context, name, accountID string) (readerKey, error) {
	keys, err := l.abs.Keys(ctx)
	if err != nil {
		return readerKey{}, err
	}
	for _, key := range keys {
		if key.Name == listenKeyPrefix+name {
			if err := l.abs.RevokeKey(ctx, key.ID); err != nil {
				return readerKey{}, err
			}
		}
	}
	id, key, err := l.abs.MintKey(ctx, listenKeyPrefix+name, accountID)
	if err != nil {
		return readerKey{}, err
	}
	abandon := func(err error) (readerKey, error) {
		// The request may be over; the key must still not be left behind.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
		defer cancel()
		_ = l.abs.RevokeKey(cleanup, id)
		return readerKey{}, err
	}
	client := l.abs.AsReader(key)
	me, err := client.Me(ctx)
	if err != nil {
		return abandon(err)
	}
	if me.ID != accountID {
		return abandon(adapters.Failure{Code: "invalid_response"})
	}
	sealed, err := l.vault.seal(credentialAAD(name, absID, accountID), []byte(key))
	if err != nil {
		return abandon(err)
	}
	at := l.now().UTC()
	err = l.db.SaveReaderCredential(ctx, store.ReaderCredential{Reader: name, Service: absID, Account: accountID,
		KeyID: id, Sealed: sealed, CreatedAt: at, CheckedAt: at})
	if err != nil {
		return abandon(err)
	}
	log.Print("listen: made an Audiobookshelf key for a Reader")
	return readerKey{abs: client, sealed: sealed, account: accountID, id: id}, nil
}

// asReader runs one piece of work as the Reader. When Audiobookshelf turns
// the Reader's key away, the hub makes a new key and runs the work once more.
func (l *listenHub) asReader(ctx context.Context, who reader, work func(*adapters.ABSReader) error) error {
	key, err := l.key(ctx, who, nil)
	if err != nil {
		return err
	}
	err = work(key.abs)
	var failure adapters.Failure
	if !errors.As(err, &failure) || failure.Status != http.StatusUnauthorized {
		return err
	}
	if key, err = l.key(ctx, who, key.sealed); err != nil {
		return err
	}
	return work(key.abs)
}

// canListen reports whether the bookcase should offer a Reader the app's own
// player: Listen is on and the Reader has one Audiobookshelf account.
func (h *Server) canListen(cfg config, who reader) bool {
	if h.listen == nil || strings.TrimSpace(who.Username) == "" {
		return false
	}
	data, ok := h.snapshot(absID, who)
	return ok && matchReader(data.Data.Readers, who, cfg.IdentityMappings[absID]) != nil
}
