package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const currentVersion = 1

type CodeRecord struct {
	Status            string    `json:"status"`
	Platform          string    `json:"platform,omitempty"`
	RejectedPlatforms []string  `json:"rejectedPlatforms,omitempty"`
	CodeNumber        int       `json:"codeNumber,omitempty"`
	Message           string    `json:"message,omitempty"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

type RoleMeta struct {
	Key      string
	Nickname string
	Server   string
}

type RoleState struct {
	Nickname string                `json:"nickname,omitempty"`
	Server   string                `json:"server,omitempty"`
	Codes    map[string]CodeRecord `json:"codes,omitempty"`
}

type AuthAlertState struct {
	Active         bool      `json:"active"`
	TokenHash      string    `json:"tokenHash"`
	LastNotifiedAt time.Time `json:"lastNotifiedAt"`
	LastError      string    `json:"lastError"`
}

type FailureAlertState struct {
	Error          string    `json:"error"`
	LastNotifiedAt time.Time `json:"lastNotifiedAt"`
}

type AccountState struct {
	LastCheckInDate string                        `json:"lastCheckInDate,omitempty"`
	KnownRoles      []string                      `json:"knownRoles,omitempty"`
	AuthAlert       *AuthAlertState               `json:"authAlert,omitempty"`
	FailureAlerts   map[string]*FailureAlertState `json:"failureAlerts,omitempty"`
	Roles           map[string]*RoleState         `json:"roles,omitempty"`
}

type fileData struct {
	Version  int                      `json:"version"`
	Accounts map[string]*AccountState `json:"accounts"`
}

type Store struct {
	mu   sync.Mutex
	path string
	data fileData
}

func Open(path string) (*Store, error) {
	s := &Store{
		path: path,
		data: fileData{
			Version:  currentVersion,
			Accounts: make(map[string]*AccountState),
		},
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read cache %q: %w", path, err)
		}
	} else if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("parse cache %q: %w", path, err)
		}
	}
	if s.data.Version == 0 {
		s.data.Version = currentVersion
	}
	if s.data.Accounts == nil {
		s.data.Accounts = make(map[string]*AccountState)
	}
	if err := s.verifyWritable(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) verifyWritable() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cache directory %q is not writable: %w", dir, err)
	}
	probe, err := os.CreateTemp(dir, ".cache-write-check-*")
	if err != nil {
		return fmt.Errorf("cache directory %q is not writable: %w", dir, err)
	}
	probePath := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probePath)
	return nil
}

// TokenHash returns a short non-reversible SHA-256 fingerprint of a token
// so cache.json never persists raw credentials.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

func (s *Store) accountLocked(accountKey string) *AccountState {
	st, ok := s.data.Accounts[accountKey]
	if !ok || st == nil {
		st = &AccountState{}
		s.data.Accounts[accountKey] = st
	}
	if st.Roles == nil {
		st.Roles = make(map[string]*RoleState)
	}
	if st.FailureAlerts == nil {
		st.FailureAlerts = make(map[string]*FailureAlertState)
	}
	return st
}

// mutateLocked snapshots current fileData, applies fn, persists to disk, and
// rolls back in-memory state if persistence fails so memory never diverges from disk.
func (s *Store) mutateLocked(fn func()) error {
	snapshot, err := json.Marshal(s.data)
	if err != nil {
		return fmt.Errorf("snapshot cache: %w", err)
	}
	fn()
	if err := s.saveLocked(); err != nil {
		var restored fileData
		if uerr := json.Unmarshal(snapshot, &restored); uerr == nil {
			if restored.Accounts == nil {
				restored.Accounts = make(map[string]*AccountState)
			}
			s.data = restored
		}
		return err
	}
	return nil
}

// SyncKnownRoles records the current active role list for an account so
// partially failed multi-role runs are retried and unbound roles are pruned.
func (s *Store) SyncKnownRoles(accountKey string, roles []RoleMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys := make([]string, 0, len(roles))
	for _, r := range roles {
		if r.Key != "" && !slices.Contains(keys, r.Key) {
			keys = append(keys, r.Key)
		}
	}

	return s.mutateLocked(func() {
		acc := s.accountLocked(accountKey)
		acc.KnownRoles = keys
		for _, r := range roles {
			if r.Key == "" {
				continue
			}
			rs, ok := acc.Roles[r.Key]
			if !ok || rs == nil {
				rs = &RoleState{Codes: make(map[string]CodeRecord)}
				acc.Roles[r.Key] = rs
			}
			if rs.Codes == nil {
				rs.Codes = make(map[string]CodeRecord)
			}
			rs.Nickname = r.Nickname
			rs.Server = r.Server
		}
	})
}

func codeProcessedForPlatforms(rec CodeRecord, platforms []string) bool {
	if rec.Status != "platform_rejected" {
		return true
	}
	if len(platforms) == 0 {
		return true
	}
	for _, p := range platforms {
		if !slices.Contains(rec.RejectedPlatforms, p) {
			return false
		}
	}
	return true
}

// IsCodeProcessed reports whether code is already terminally handled for roleKey
// across all configured platforms.
func (s *Store) IsCodeProcessed(accountKey, roleKey, code string, platforms []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil {
		return false
	}
	role, ok := acc.Roles[roleKey]
	if !ok || role == nil {
		return false
	}
	rec, exists := role.Codes[code]
	if !exists {
		return false
	}
	return codeProcessedForPlatforms(rec, platforms)
}

// PendingPlatforms filters configured platforms down to those not yet rejected for code.
func (s *Store) PendingPlatforms(accountKey, roleKey, code string, platforms []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil {
		return slices.Clone(platforms)
	}
	role, ok := acc.Roles[roleKey]
	if !ok || role == nil {
		return slices.Clone(platforms)
	}
	rec, exists := role.Codes[code]
	if !exists || rec.Status != "platform_rejected" {
		return slices.Clone(platforms)
	}
	out := make([]string, 0, len(platforms))
	for _, p := range platforms {
		if !slices.Contains(rec.RejectedPlatforms, p) {
			out = append(out, p)
		}
	}
	return out
}

// AllCodesProcessedForKnownRoles returns true when the account has a known active
// role list and every code has already been handled for every active role and platform.
func (s *Store) AllCodesProcessedForKnownRoles(accountKey string, codes, platforms []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(codes) == 0 {
		return true
	}
	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil || len(acc.KnownRoles) == 0 {
		return false
	}
	for _, roleKey := range acc.KnownRoles {
		role, ok := acc.Roles[roleKey]
		if !ok || role == nil {
			return false
		}
		for _, c := range codes {
			rec, exists := role.Codes[c]
			if !exists || !codeProcessedForPlatforms(rec, platforms) {
				return false
			}
		}
	}
	return true
}

func (s *Store) MarkCode(accountKey, roleKey, nickname, server, code string, rec CodeRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.mutateLocked(func() {
		acc := s.accountLocked(accountKey)
		if !slices.Contains(acc.KnownRoles, roleKey) {
			acc.KnownRoles = append(acc.KnownRoles, roleKey)
		}
		role, ok := acc.Roles[roleKey]
		if !ok || role == nil {
			role = &RoleState{Codes: make(map[string]CodeRecord)}
			acc.Roles[roleKey] = role
		}
		if role.Codes == nil {
			role.Codes = make(map[string]CodeRecord)
		}
		role.Nickname = nickname
		role.Server = server
		if rec.UpdatedAt.IsZero() {
			rec.UpdatedAt = time.Now().UTC()
		}
		if rec.Status == "platform_rejected" {
			if prev, exists := role.Codes[code]; exists && prev.Status == "platform_rejected" {
				merged := slices.Clone(prev.RejectedPlatforms)
				for _, p := range rec.RejectedPlatforms {
					if !slices.Contains(merged, p) {
						merged = append(merged, p)
					}
				}
				rec.RejectedPlatforms = merged
			}
		}
		role.Codes[code] = rec
	})
}

func (s *Store) LastCheckInDate(accountKey string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if acc, ok := s.data.Accounts[accountKey]; ok && acc != nil {
		return acc.LastCheckInDate
	}
	return ""
}

func (s *Store) SetLastCheckInDate(accountKey, date string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if acc, ok := s.data.Accounts[accountKey]; ok && acc != nil && acc.LastCheckInDate == date {
		return nil
	}
	return s.mutateLocked(func() {
		acc := s.accountLocked(accountKey)
		acc.LastCheckInDate = date
	})
}

// ShouldAlertAuth returns true only once per unique expired token hash until cleared.
func (s *Store) ShouldAlertAuth(accountKey, tokenHash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil || acc.AuthAlert == nil || !acc.AuthAlert.Active {
		return true
	}
	return acc.AuthAlert.TokenHash != tokenHash
}

func (s *Store) RecordAuthAlert(accountKey, tokenHash, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.mutateLocked(func() {
		acc := s.accountLocked(accountKey)
		acc.AuthAlert = &AuthAlertState{
			Active:         true,
			TokenHash:      tokenHash,
			LastNotifiedAt: time.Now().UTC(),
			LastError:      errMsg,
		}
	})
}

func (s *Store) ClearAuthAlert(accountKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil || acc.AuthAlert == nil || !acc.AuthAlert.Active {
		return nil
	}
	return s.mutateLocked(func() {
		s.accountLocked(accountKey).AuthAlert = nil
	})
}

// ShouldAlertFailure deduplicates identical failures within the cooldown window.
func (s *Store) ShouldAlertFailure(accountKey, scope, errMsg string, cooldown time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil {
		return true
	}
	prev, ok := acc.FailureAlerts[scope]
	if !ok || prev == nil {
		return true
	}
	if prev.Error != errMsg {
		return true
	}
	return time.Since(prev.LastNotifiedAt) >= cooldown
}

func (s *Store) RecordFailureAlert(accountKey, scope, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.mutateLocked(func() {
		acc := s.accountLocked(accountKey)
		acc.FailureAlerts[scope] = &FailureAlertState{
			Error:          errMsg,
			LastNotifiedAt: time.Now().UTC(),
		}
	})
}

func (s *Store) ClearFailureAlert(accountKey, scope string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, ok := s.data.Accounts[accountKey]
	if !ok || acc == nil {
		return nil
	}
	if _, exists := acc.FailureAlerts[scope]; !exists {
		return nil
	}
	return s.mutateLocked(func() {
		delete(s.accountLocked(accountKey).FailureAlerts, scope)
	})
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create cache dir %q: %w", dir, err)
	}

	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal cache: %w", err)
	}
	b = append(b, '\n')

	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write temp cache: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit cache file: %w", err)
	}
	return nil
}
