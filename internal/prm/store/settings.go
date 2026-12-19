package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/gnacho/ocapps/internal/common/i18n"
)

// SettingNtfyTopic is the ntfy topic reminders are delivered to, per user.
//
// Worth knowing before putting one here: on ntfy a topic is the whole access
// control. Anybody who knows it can both publish to it and subscribe to it, so
// it behaves like a bearer token rather than a name. A topic called "nacho" is
// a public mailbox; a long random one is a private one. The client should
// suggest a random string, and the validation below allows 64 characters for
// exactly that reason.
const SettingNtfyTopic = "ntfy_topic"

// SettingLanguage is the language the delivered reminders are worded in
// (issue #138).
//
// It is stored here, next to the topic, and not read from another module:
// reminders have to keep working when news is disabled, which is the same
// reason this table exists at all. The value is written by the settings
// endpoint, which is a request and therefore the one moment where both the
// user's choice and their Accept-Language header are available - delivery runs
// on a timer and has neither.
//
// Only "es" and "en" are stored. "auto" is the absence of a choice, so it
// clears the row: one representation of "not set" rather than two.
const SettingLanguage = "language"

// ntfyTopicRe mirrors what ntfy accepts in a topic, which is also what keeps
// the value safe to put in a URL path: no slashes, no dots, nothing to escape.
var ntfyTopicRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Settings is the per-user configuration of the module. An empty field means
// "not set", and setting a field to empty is how it is cleared: for the topic
// that is how a user turns reminder delivery off.
type Settings struct {
	NtfyTopic string `json:"ntfy_topic"`
	// Language is always one of auto|es|en when read: a user who never chose
	// reads as "auto" rather than as an empty string, so a client can bind a
	// selector to it without inventing a fourth state.
	Language string `json:"language"`
}

// Settings reads the settings of a user. A user with no row gets the zero
// value rather than an error: not having configured anything is not a failure.
func (s *Store) Settings(user string) (Settings, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return Settings{}, fmt.Errorf("%w: a user is required", ErrInvalid)
	}
	rows, err := s.db.Query(`SELECT key, value FROM prm_settings WHERE user = ?`, user)
	if err != nil {
		return Settings{}, fmt.Errorf("prm: read settings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out Settings
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return Settings{}, fmt.Errorf("prm: read settings: %w", err)
		}
		// An unknown key is ignored rather than rejected: a downgrade must not
		// make the endpoint fail on a row written by a newer version.
		switch k {
		case SettingNtfyTopic:
			out.NtfyTopic = v
		case SettingLanguage:
			out.Language = v
		}
	}
	if err := rows.Err(); err != nil {
		return Settings{}, fmt.Errorf("prm: read settings: %w", err)
	}
	if out.Language == "" {
		out.Language = "auto"
	}
	return out, nil
}

// SetSettings replaces the settings of a user and returns what is stored
// afterwards. It is a full replacement, not a patch: the fields of Settings are
// the complete set, so an absent field in the JSON body clears that setting.
func (s *Store) SetSettings(user string, in Settings) (Settings, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return Settings{}, fmt.Errorf("%w: a user is required", ErrInvalid)
	}
	topic := strings.TrimSpace(in.NtfyTopic)
	if topic != "" && !ntfyTopicRe.MatchString(topic) {
		return Settings{}, fmt.Errorf("%w: ntfy_topic must be 1 to 64 characters of letters, digits, hyphen or underscore", ErrInvalid)
	}
	lang := strings.ToLower(strings.TrimSpace(in.Language))
	if !i18n.Valid(lang) {
		return Settings{}, fmt.Errorf("%w: language must be auto, es or en, got %q", ErrInvalid, in.Language)
	}
	if lang == "auto" {
		// Absence is the representation of "no choice", the same way an empty
		// topic deletes its row. Storing the literal "auto" would be an
		// equivalent mutant from the outside - the read path normalises it
		// back and delivery resolves it to English either way, as mutation
		// testing confirmed - so this line is about not keeping a row that
		// says nothing, not about correctness.
		lang = ""
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Settings{}, fmt.Errorf("prm: set settings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := s.nowUnix()
	if err := upsertSetting(tx, user, SettingNtfyTopic, topic, now); err != nil {
		return Settings{}, err
	}
	if err := upsertSetting(tx, user, SettingLanguage, lang, now); err != nil {
		return Settings{}, err
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, fmt.Errorf("prm: set settings: %w", err)
	}
	out := Settings{NtfyTopic: topic, Language: lang}
	if out.Language == "" {
		out.Language = "auto"
	}
	return out, nil
}

// upsertSetting writes one key, or removes it when the value is empty. Storing
// an empty string instead would make "cleared" and "set to nothing" two
// different states of the same absence.
func upsertSetting(tx *sql.Tx, user, key, value string, now int64) error {
	if value == "" {
		if _, err := tx.Exec(`DELETE FROM prm_settings WHERE user = ? AND key = ?`, user, key); err != nil {
			return fmt.Errorf("prm: clear setting %s: %w", key, err)
		}
		return nil
	}
	_, err := tx.Exec(`
		INSERT INTO prm_settings (user, key, value, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(user, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		user, key, value, now)
	if err != nil {
		return fmt.Errorf("prm: set setting %s: %w", key, err)
	}
	return nil
}

// NotifyTarget returns where a reminder goes and the language it is worded in.
// The topic is empty when the user has not configured one. The delivery engine
// asks per user and never falls back to a shared topic: one topic for the whole
// instance would announce a birthday out of one user's address book on another
// user's phone.
//
// Both values come from one read on purpose. Two methods would be two queries
// that have to agree about the same user, and the first thing to go wrong with
// that is a reminder delivered to one person in another person's language.
func (s *Store) NotifyTarget(user string) (topic, language string, err error) {
	set, err := s.Settings(user)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", "", err
	}
	return set.NtfyTopic, set.Language, nil
}
