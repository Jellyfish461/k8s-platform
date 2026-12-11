package store

import (
	"context"
	"errors"
	"testing"

	"k8s-platform/internal/auth"
)

func TestUserRegistrationAndRoleInvariants(t *testing.T) {
	repository, _ := newPostgres(t)
	ctx := context.Background()

	count, err := repository.CountUsers(ctx)
	if err != nil || count != 0 {
		t.Fatalf("initial users = %d, err = %v", count, err)
	}
	firstHash, err := auth.HashPassword("first-password")
	if err != nil {
		t.Fatalf("hash first password: %v", err)
	}
	first, firstUser, err := repository.RegisterUser(ctx, RegisterUserInput{
		Email: "owner@example.invalid", DisplayName: "负责人", PasswordHash: firstHash,
	}, false, auth.RoleViewer)
	if err != nil || !firstUser || first.Role != auth.RoleAdmin {
		t.Fatalf("first registration = %+v first=%v err=%v", first, firstUser, err)
	}

	replacementHash, err := auth.HashPassword("replacement-password")
	if err != nil {
		t.Fatalf("hash replacement password: %v", err)
	}
	seeded, err := repository.EnsureAdmin(ctx, "owner@example.invalid", "被忽略的显示名", replacementHash)
	if err != nil {
		t.Fatalf("ensure existing admin: %v", err)
	}
	if seeded.ID != first.ID || !auth.VerifyPassword(seeded.PasswordHash, "first-password") {
		t.Fatal("EnsureAdmin must not reset an existing administrator password")
	}

	secondHash, err := auth.HashPassword("second-password")
	if err != nil {
		t.Fatalf("hash second password: %v", err)
	}
	second, firstUser, err := repository.RegisterUser(ctx, RegisterUserInput{
		Email: "operator@example.invalid", DisplayName: "值班", PasswordHash: secondHash,
	}, true, auth.RoleViewer)
	if err != nil || firstUser || second.Role != auth.RoleViewer {
		t.Fatalf("second registration = %+v first=%v err=%v", second, firstUser, err)
	}
	promoted, err := repository.UpdateUserRole(ctx, second.ID, auth.RoleApprover)
	if err != nil || promoted.Role != auth.RoleApprover {
		t.Fatalf("promote = %+v err=%v", promoted, err)
	}
	if _, err := repository.UpdateUserRole(ctx, first.ID, auth.RoleViewer); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin error = %v, want ErrLastAdmin", err)
	}
	if _, _, err := repository.RegisterUser(ctx, RegisterUserInput{
		Email: "third@example.invalid", DisplayName: "第三人", PasswordHash: secondHash,
	}, false, auth.RoleViewer); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("closed registration error = %v, want ErrRegistrationClosed", err)
	}
	if _, err := repository.EnsureAdmin(ctx, "second-owner@example.invalid", "第二管理员", replacementHash); err != nil {
		t.Fatalf("seed second admin: %v", err)
	}
	if _, err := repository.UpdateUserRole(ctx, first.ID, auth.RoleViewer); err != nil {
		t.Fatalf("demote admin after adding another: %v", err)
	}
}
