package auth

import (
	"crypto/rand"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

const (
	// MinPasswordLength is the shortest password accepted when a password is set.
	MinPasswordLength = 12
	// MaxPasswordBytes is bcrypt's input limit; longer passwords are refused rather than truncated.
	MaxPasswordBytes = 72
)

// ValidateNewPassword checks a password that is about to be stored.
func ValidateNewPassword(password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("password must be at most %d bytes", MaxPasswordBytes)
	}
	return nil
}

// dummyHash is compared against when a login names an unknown user. Built at init so the first such
// login does not pay for generating it (which would itself be a timing difference).
var dummyHash = func() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	h, _ := bcrypt.GenerateFromPassword(b, bcrypt.DefaultCost)
	return h
}()

// CheckPassword reports whether password matches hash. When the user does not exist (found is false)
// it still runs one bcrypt comparison against a throwaway hash, so a login for an unknown username
// takes as long as one with a wrong password and response time does not reveal which usernames exist.
func CheckPassword(hash string, found bool, password string) bool {
	if !found {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
