package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"refity/backend/internal/netutil"
)

// TokenTTL is how long a web UI session token is valid. Tokens can be revoked earlier: see UserLookup.
const TokenTTL = 24 * time.Hour

var (
	secretMu  sync.RWMutex
	jwtSecret []byte
)

// InitSecret sets the JWT signing secret (call from main with cfg.JWTSecret). Required before GenerateToken/ValidateToken.
func InitSecret(secret string) {
	secretMu.Lock()
	jwtSecret = []byte(secret)
	secretMu.Unlock()
}

func signingKey() ([]byte, error) {
	secretMu.RLock()
	defer secretMu.RUnlock()
	if len(jwtSecret) == 0 {
		return nil, errors.New("JWT secret is not configured")
	}
	return jwtSecret, nil
}

type Claims struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	// TokenVersion must equal the user's current token_version. Changing the password or logging out
	// bumps it, which invalidates every token issued before.
	TokenVersion int64 `json:"tv"`
	jwt.RegisteredClaims
}

// CurrentUser is the authoritative state of a user, read from the database on every request.
type CurrentUser struct {
	ID           int64
	Username     string
	Role         string
	TokenVersion int64
}

// UserLookup loads a user by ID. It returns an error when the user no longer exists.
type UserLookup func(id int64) (CurrentUser, error)

var (
	lookupMu   sync.RWMutex
	userLookup UserLookup
)

// SetUserLookup installs the database lookup the middleware uses to re-check every token. Without it
// the middleware rejects all tokens: a token alone cannot say whether it was revoked or whether the
// user's role has changed since it was issued.
func SetUserLookup(fn UserLookup) {
	lookupMu.Lock()
	userLookup = fn
	lookupMu.Unlock()
}

func GenerateToken(userID int64, username, role string, tokenVersion int64) (string, error) {
	key, err := signingKey()
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := Claims{
		UserID:       userID,
		Username:     username,
		Role:         role,
		TokenVersion: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(TokenTTL)),
			IssuedAt:  jwt.NewNumericDate(now),
			Issuer:    "refity",
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
}

func ValidateToken(tokenString string) (*Claims, error) {
	key, err := signingKey()
	if err != nil {
		return nil, err
	}
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		return key, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer("refity"), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}
	return nil, errors.New("invalid token")
}

// Authenticate validates the bearer token of r and re-checks it against the database: the user must
// still exist and the token's version must be current. The returned claims carry the user's role and
// name as they are now, not as they were when the token was issued.
func Authenticate(r *http.Request) (*Claims, error) {
	authHeader := r.Header.Get("Authorization")
	scheme, tokenString, ok := strings.Cut(authHeader, " ")
	if !ok || scheme != "Bearer" || tokenString == "" {
		return nil, errors.New("missing or malformed bearer token")
	}
	claims, err := ValidateToken(tokenString)
	if err != nil {
		return nil, err
	}
	lookupMu.RLock()
	lookup := userLookup
	lookupMu.RUnlock()
	if lookup == nil {
		return nil, errors.New("user lookup is not configured")
	}
	user, err := lookup(claims.UserID)
	if err != nil {
		return nil, fmt.Errorf("user %d: %w", claims.UserID, err)
	}
	if user.TokenVersion != claims.TokenVersion {
		return nil, errors.New("token has been revoked")
	}
	claims.Username = user.Username
	claims.Role = user.Role
	return claims, nil
}

type contextKey string

const claimsContextKey contextKey = "claims"

func JWTMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, err := Authenticate(r)
		if err != nil {
			http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
			return
		}
		// Claims travel in the request context only; request headers are client-controlled.
		ctx := context.WithValue(r.Context(), claimsContextKey, claims)
		ctx = WithActor(ctx, Actor{Name: claims.Username, Kind: ActorUser, IP: netutil.ClientIP(r)})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func AdminMiddleware(next http.Handler) http.Handler {
	return JWTMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, role := GetUserFromRequest(r); role != "admin" {
			http.Error(w, "Forbidden: admin access required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// GetUserFromRequest returns the authenticated user set by JWTMiddleware, or zero values when the
// request did not pass through it. It never reads request headers, which the client controls.
func GetUserFromRequest(r *http.Request) (int64, string, string) {
	if claims, ok := r.Context().Value(claimsContextKey).(*Claims); ok {
		return claims.UserID, claims.Username, claims.Role
	}
	return 0, "", ""
}
