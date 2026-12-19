package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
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

// ntfyTopicRe mirrors what ntfy accepts in a topic, which is also what keeps
// the value safe to put in a URL path: no slashes, no dots, nothing to escape.
var ntfyTopicRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Settings is the per-user configuration of the module. An empty field means
// "not set", and setting a field to empty is how it is cleared: for the topic
// that is how a user turns reminder delivery off.
type Settings struct {
	NtfyTopic string `json:"ntfy_topic"`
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
		if k == SettingNtfyTopic {
			out.NtfyTopic = v
		}
	}
	if err := rows.Err(); err != nil {
		return Settings{}, fmt.Errorf("prm: read settings: %w", err)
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

	tx, err := s.db.Begin()
	if err != nil {
		return Settings{}, fmt.Errorf("prm: set settings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertSetting(tx, user, SettingNtfyTopic, topic, s.nowUnix()); err != nil {
		return Settings{}, err
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, fmt.Errorf("prm: set settings: %w", err)
	}
	return Settings{NtfyTopic: topic}, nil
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

// NotifyTopic returns the delivery topic of a user, empty when they have not
// configured one. The delivery engine asks per user and never falls back to a
// shared topic: one topic for the whole instance would announce a birthday
// out of one user's address book on another user's phone.
func (s *Store) NotifyTopic(user string) (string, error) {
	set, err := s.Settings(user)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	return set.NtfyTopic, nil
}
