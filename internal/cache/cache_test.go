package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStorePersistenceAndDeduplication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "cache.json")
	plats := []string{"iOS", "Windows"}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open new store: %v", err)
	}

	if s.IsCodeProcessed("Main", "3_100_2", "CODE1", plats) {
		t.Fatal("expected CODE1 unprocessed")
	}
	if s.AllCodesProcessedForKnownRoles("Main", []string{"CODE1"}, plats) {
		t.Fatal("expected false when no roles cached yet")
	}

	if err := s.SyncKnownRoles("Main", []RoleMeta{
		{Key: "3_100_2", Nickname: "OpA", Server: "Asia"},
		{Key: "3_200_3", Nickname: "OpB", Server: "US"},
	}); err != nil {
		t.Fatalf("SyncKnownRoles: %v", err)
	}

	if err := s.MarkCode("Main", "3_100_2", "OpA", "Asia", "CODE1", CodeRecord{
		Status:   "redeemed",
		Platform: "iOS",
	}); err != nil {
		t.Fatalf("MarkCode: %v", err)
	}

	if !s.IsCodeProcessed("Main", "3_100_2", "CODE1", plats) {
		t.Fatal("expected CODE1 processed for role A")
	}
	// Role B has not processed CODE1 yet -> must NOT skip!
	if s.AllCodesProcessedForKnownRoles("Main", []string{"CODE1"}, plats) {
		t.Fatal("expected false because role B still needs CODE1")
	}

	if err := s.MarkCode("Main", "3_200_3", "OpB", "US", "CODE1", CodeRecord{
		Status:   "redeemed",
		Platform: "iOS",
	}); err != nil {
		t.Fatalf("MarkCode role B: %v", err)
	}
	if !s.AllCodesProcessedForKnownRoles("Main", []string{"CODE1"}, plats) {
		t.Fatal("expected all codes processed across both known roles")
	}

	// Platform-rejected code should retry when a new platform is added.
	if err := s.MarkCode("Main", "3_100_2", "OpA", "Asia", "PC_ONLY", CodeRecord{
		Status:            "platform_rejected",
		Platform:          "iOS",
		RejectedPlatforms: []string{"iOS"},
	}); err != nil {
		t.Fatalf("MarkCode platform_rejected: %v", err)
	}
	if !s.IsCodeProcessed("Main", "3_100_2", "PC_ONLY", []string{"iOS"}) {
		t.Fatal("expected PC_ONLY processed when only iOS is configured")
	}
	if s.IsCodeProcessed("Main", "3_100_2", "PC_ONLY", []string{"iOS", "Windows"}) {
		t.Fatal("expected PC_ONLY NOT processed once Windows is added")
	}
	pending := s.PendingPlatforms("Main", "3_100_2", "PC_ONLY", []string{"iOS", "Windows"})
	if len(pending) != 1 || pending[0] != "Windows" {
		t.Fatalf("PendingPlatforms = %v, want [Windows]", pending)
	}

	// Auth alert deduplication: alert once per token hash, re-alert on new token hash, clear on success.
	h1 := TokenHash("token-1")
	h2 := TokenHash("token-2")
	if !s.ShouldAlertAuth("Main", h1) {
		t.Fatal("expected first auth alert to fire")
	}
	if err := s.RecordAuthAlert("Main", h1, "expired"); err != nil {
		t.Fatalf("RecordAuthAlert: %v", err)
	}
	if s.ShouldAlertAuth("Main", h1) {
		t.Fatal("expected duplicate auth alert suppressed for same token hash")
	}
	if !s.ShouldAlertAuth("Main", h2) {
		t.Fatal("expected auth alert to fire for updated token hash")
	}
	if err := s.ClearAuthAlert("Main"); err != nil {
		t.Fatalf("ClearAuthAlert: %v", err)
	}
	if !s.ShouldAlertAuth("Main", h1) {
		t.Fatal("expected auth alert re-enabled after clear")
	}

	// Failure cooldown deduplication.
	if !s.ShouldAlertFailure("Main", "checkIn", "timeout", time.Hour) {
		t.Fatal("expected first failure alert to fire")
	}
	if err := s.RecordFailureAlert("Main", "checkIn", "timeout"); err != nil {
		t.Fatalf("RecordFailureAlert: %v", err)
	}
	if s.ShouldAlertFailure("Main", "checkIn", "timeout", time.Hour) {
		t.Fatal("expected identical failure suppressed within cooldown")
	}
	if !s.ShouldAlertFailure("Main", "checkIn", "502 bad gateway", time.Hour) {
		t.Fatal("expected different error message to alert immediately")
	}

	// Reload from disk and verify persistence.
	reloaded, err := Open(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	if !reloaded.IsCodeProcessed("Main", "3_100_2", "CODE1", plats) {
		t.Fatal("expected persisted CODE1 after reload")
	}
}

func TestStoreRollbackOnWriteFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ro")
	path := filepath.Join(dir, "cache.json")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Make directory read-only so save fails.
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer func() { _ = os.Chmod(dir, 0o755) }()

	err = s.MarkCode("Main", "3_100_2", "Op", "Asia", "UNSAVED", CodeRecord{Status: "redeemed"})
	if err == nil {
		t.Fatal("expected write error on read-only dir")
	}
	if s.IsCodeProcessed("Main", "3_100_2", "UNSAVED", []string{"iOS"}) {
		t.Fatal("expected in-memory state rolled back after write failure")
	}
}
