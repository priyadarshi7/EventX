package service_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

func TestLoginWithGoogle_CreatesThenFindsBySubject(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	sub := "sub-" + uuid.NewString()
	email := uuid.NewString() + "@example.com"

	u1, err := svc.LoginWithGoogle(ctx, sub, email, "Asha")
	require.NoError(t, err)
	require.Equal(t, email, u1.Email)
	require.Equal(t, "Asha", u1.Name)
	require.Equal(t, "user", u1.Role)
	require.Nil(t, u1.PasswordHash, "a Google-created account has no password")

	u2, err := svc.LoginWithGoogle(ctx, sub, email, "Asha")
	require.NoError(t, err)
	require.Equal(t, u1.ID, u2.ID, "second login finds the same user")

	// Linking is by subject: the user changing their Google email later must
	// still land on the same account, and must not create a duplicate.
	u3, err := svc.LoginWithGoogle(ctx, sub, "renamed-"+email, "Asha")
	require.NoError(t, err)
	require.Equal(t, u1.ID, u3.ID)

	// Such an account has no password login at all.
	_, err = svc.Login(ctx, email, "correct-horse")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
}

// The pre-account-takeover scenario: an attacker registers the victim's email
// with a password first. The victim's Google login must NOT link to it.
func TestLoginWithGoogle_RefusesToLinkExistingPasswordAccount(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	email := uuid.NewString() + "@example.com"

	_, err := svc.Register(ctx, email, "Attacker", "attacker-password")
	require.NoError(t, err)

	_, err = svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), email, "Victim")
	require.ErrorIs(t, err, service.ErrAccountExists)

	// Email comparison is case-insensitive (citext), like everywhere else.
	_, err = svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), upper(email), "Victim")
	require.ErrorIs(t, err, service.ErrAccountExists)
}

// A different Google account claiming an email already owned by another Google
// identity is also refused.
func TestLoginWithGoogle_DifferentSubjectSameEmailRefused(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	email := uuid.NewString() + "@example.com"

	_, err := svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), email, "First")
	require.NoError(t, err)
	_, err = svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), email, "Second")
	require.ErrorIs(t, err, service.ErrAccountExists)
}

// Many simultaneous FIRST logins for the same Google account (double-clicked
// button, retries) must converge on exactly one user.
func TestLoginWithGoogle_ConcurrentFirstLoginCreatesOneUser(t *testing.T) {
	svc := newService(t)
	sub := "sub-" + uuid.NewString()
	email := uuid.NewString() + "@example.com"

	const n = 8
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, err := svc.LoginWithGoogle(context.Background(), sub, email, "Asha")
			ids[i], errs[i] = u.ID, err
		}()
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	var count int
	require.NoError(t, testDB(t).QueryRow(context.Background(),
		`SELECT count(*) FROM identities WHERE provider='google' AND subject=$1`, sub).Scan(&count))
	require.Equal(t, 1, count)
}

func TestLoginWithGoogle_LongOrEmptyNameIsNormalised(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()

	local := "who" + uuid.NewString()[:8]
	u, err := svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), local+"@example.com", "  ")
	require.NoError(t, err)
	require.Equal(t, local, u.Name, "empty name falls back to the email's local part")

	long := make([]rune, 300)
	for i := range long {
		long[i] = 'é'
	}
	u, err = svc.LoginWithGoogle(ctx, "sub-"+uuid.NewString(), uuid.NewString()+"@example.com", string(long))
	require.NoError(t, err)
	require.Len(t, []rune(u.Name), 100)
}
