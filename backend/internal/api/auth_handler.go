package api

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/netutil"
	"refity/backend/internal/ratelimit"

	"golang.org/x/crypto/bcrypt"
)

// loginLimiter counts failed web UI logins per client address (see netutil.ClientIP for how the
// address is resolved behind proxies).
var loginLimiter = loginLimiterFresh()

type AuthHandler struct {
	db *database.Database
}

func NewAuthHandler(db *database.Database) *AuthHandler {
	return &AuthHandler{db: db}
}

func (h *AuthHandler) LoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ip := netutil.ClientIP(r)
	if !loginLimiter.Allow(ip) {
		log.Printf("Login rate limited for IP: %s", ip)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Too many login attempts. Try again later.",
		})
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// An unknown user and a wrong password take the same time and get the same answer.
	user, err := h.db.GetUserByUsername(req.Username)
	found := err == nil
	hash := ""
	if found {
		hash = user.PasswordHash
	}
	if !auth.CheckPassword(hash, found, req.Password) {
		loginLimiter.Record(ip)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Invalid username or password",
		})
		return
	}

	// Generate JWT token
	token, err := auth.GenerateToken(user.ID, user.Username, user.Role, user.TokenVersion)
	if err != nil {
		http.Error(w, "Failed to generate token", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"token":   token,
		"user": map[string]interface{}{
			"id":       user.ID,
			"username": user.Username,
			"role":     user.Role,
		},
		"message": "Login successful",
	})
}

// LogoutHandler revokes the caller's tokens (all of them: tokens are not tracked individually, so
// logging out ends every session of that user). Routed behind JWTMiddleware.
func (h *AuthHandler) LogoutHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _, _ := auth.GetUserFromRequest(r)
	if err := h.db.RevokeTokens(userID); err != nil {
		log.Printf("Logout: revoke tokens for user %d: %v", userID, err)
		http.Error(w, "Failed to log out", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Logged out successfully",
	})
}

func (h *AuthHandler) MeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	userID, username, role := auth.GetUserFromRequest(r)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"id":       userID,
		"username": username,
		"role":     role,
	})
}

func (h *AuthHandler) ChangePasswordHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	if err := auth.ValidateNewPassword(req.NewPassword); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "New " + err.Error(),
		})
		return
	}

	userID, _, _ := auth.GetUserFromRequest(r)
	user, err := h.db.GetUserByID(userID)
	if err != nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}

	if !auth.CheckPassword(user.PasswordHash, true, req.CurrentPassword) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Current password is incorrect",
		})
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, "Failed to update password", http.StatusInternalServerError)
		return
	}
	// Updating the password also revokes every existing token (including the caller's), so a stolen
	// token stops working once the password is changed. The caller gets a fresh token to stay logged in.
	if err := h.db.UpdateUserPassword(userID, string(hashed)); err != nil {
		http.Error(w, "Failed to update password", http.StatusInternalServerError)
		return
	}
	updated, err := h.db.GetUserByID(userID)
	if err != nil {
		http.Error(w, "Password updated; log in again", http.StatusInternalServerError)
		return
	}
	token, err := auth.GenerateToken(updated.ID, updated.Username, updated.Role, updated.TokenVersion)
	if err != nil {
		http.Error(w, "Password updated; log in again", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Password updated successfully",
		"token":   token,
	})
}


// loginLimiterFresh returns a new limiter with the production settings (tests reset state with it).
func loginLimiterFresh() *ratelimit.Limiter { return ratelimit.New(10, 5*time.Minute) }
