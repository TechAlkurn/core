package authorization

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/cons"

	"github.com/TechAlkurn/core/db/activerecord"

	"github.com/TechAlkurn/core/lib"
	"github.com/golang-jwt/jwt/v5"
)

type JwtService interface {
	VerifyToken(authorization string) (user map[string]any, err error)
	GenerateToken(userId uint32) string
}
type jwtService struct {
	privateKey string
	expiresAt  string
	issure     string
}

func NewJwtService() JwtService {
	privateKey := os.Getenv("SECRET_KEY")
	expiresAt := os.Getenv("TOKEN_MAXAGE")
	return &jwtService{
		privateKey: privateKey,
		expiresAt:  expiresAt,
		issure:     "Alkurn",
	}
}

func (srv *jwtService) _validate(token string) (*jwt.Token, error) {
	if splitToken := strings.Split(token, " "); len(splitToken) == 2 {
		token = splitToken[1]
	}
	return jwt.Parse(token, func(token *jwt.Token) (any, error) {
		if _, isvalid := token.Method.(*jwt.SigningMethodHMAC); !isvalid {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return []byte(srv.privateKey), nil
	})
}

// VerifyToken validates the token and returns the user it belongs to. It
// does not store the user anywhere — callers put it in the request context.
func (srv *jwtService) VerifyToken(authorization string) (user map[string]any, err error) {
	token, err := srv._validate(authorization)
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return nil, errors.New(cons.AuthRequired)
	}
	// config.Log.Printf("claims: %v\n", claims)

	if lib.IsEmpty(claims["logged_id"]) || claims["logged_id"] == 0 {
		return nil, errors.New(cons.AuthRequired)
	}
	loginId := lib.ToUint32(claims["logged_id"])
	db := activerecord.Raw("SELECT * from `user` WHERE `id` = ?", loginId).Scan(&user)
	// config.Log.Printf("user: %v\n", user)
	if err = db.Error; err != nil || lib.IsEmpty(user) {
		return nil, errors.New(cons.AuthNotExist)
	}
	return user, nil
}

type jwtClaim struct {
	LoggedId uint32 `json:"logged_id"`
	AuthKey  string `json:"auth_key"`
	Source   string `json:"source"`
	jwt.RegisteredClaims
}

func (srv *jwtService) RefreshToken(userId uint32) (any, error) {
	if srv.privateKey == "" {
		return nil, errors.New("SECRET_KEY is not set")
	}
	rtClaims := jwt.MapClaims{
		"sub": fmt.Sprint(userId),
		"exp": time.Now().Add(24 * time.Hour).Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, rtClaims).SignedString([]byte(srv.privateKey))
}

// defaultTokenLifetime is used when the jwt_token_expires_at setting is empty.
const defaultTokenLifetime = 5 * 365 * 24 * time.Hour

// tokenLifetime reads the jwt_token_expires_at setting, in seconds
// (as TOKEN_TTL is), and falls back to defaultTokenLifetime when it is 0.
func tokenLifetime() time.Duration {
	if secs := config.GetUint32("jwt_token_expires_at"); secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return defaultTokenLifetime
}

func (srv *jwtService) GenerateToken(userId uint32) string {
	if srv.privateKey == "" {
		panic(errors.New("SECRET_KEY is not set"))
	}
	authKey := lib.GenerateRandomKey(32)
	refreshToken, err := srv.RefreshToken(userId)
	if err != nil {
		panic(err)
	}
	sourceName := lib.CallerSource(2)
	if db := activerecord.Exec("UPDATE `user` SET `auth_key` = ?, `refresh_token` = ? WHERE `id` = ?", authKey, refreshToken, userId); db.Error != nil {
		panic(db.Error)
	}
	now := time.Now()
	claims := &jwtClaim{
		LoggedId: userId,
		AuthKey:  authKey,
		Source:   sourceName,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(tokenLifetime())),
			Issuer:    tokenIssuer(sourceName),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}
	t, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(srv.privateKey))
	if err != nil {
		panic(err)
	}
	return t
}

// tokenIssuer returns lib.TokenIssuer(source), or SITE_NAME when that is empty.
func tokenIssuer(source string) string {
	if iss := lib.TokenIssuer(source); iss != "" {
		return iss
	}
	return os.Getenv("SITE_NAME")
}
