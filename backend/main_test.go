package main

import (
	"os"
	"testing"
)

func TestEnsureWebCredentialsGeneratesMissingSecrets(t *testing.T) {
	cfg := WebConfig{
		UsernameEnv:      "IOT_SIM_GENERATED_TEST_USERNAME",
		PasswordEnv:      "IOT_SIM_GENERATED_TEST_PASSWORD",
		SessionSecretEnv: "IOT_SIM_GENERATED_TEST_SESSION",
	}
	t.Setenv(cfg.UsernameEnv, "")
	t.Setenv(cfg.PasswordEnv, "")
	t.Setenv(cfg.SessionSecretEnv, "")

	username, password, generated, err := ensureWebCredentials(cfg)
	if err != nil {
		t.Fatalf("ensure credentials: %v", err)
	}
	if !generated || username != "local-admin" || len(password) < 12 {
		t.Fatalf("unexpected generated credentials: username=%q password_length=%d generated=%v", username, len(password), generated)
	}
	if os.Getenv(cfg.PasswordEnv) != password || len(os.Getenv(cfg.SessionSecretEnv)) < 32 {
		t.Fatal("generated credentials were not exported")
	}
}
