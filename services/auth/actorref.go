package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"strings"
)

var base32Lower = base32.StdEncoding.WithPadding(base32.NoPadding)

// ActorRef derives the opaque pseudonym reference act_<26 base32 chars> from
// the internal user id and the Auth-only HMAC secret. It is stable for the
// lifetime of the user and cannot be reversed by analytics.
func ActorRef(secret, userID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("olion.actor_ref.v1:"))
	mac.Write([]byte(userID))
	sum := mac.Sum(nil)[:16]
	return "act_" + strings.ToLower(base32Lower.EncodeToString(sum))
}
