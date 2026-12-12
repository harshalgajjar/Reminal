// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// droidEntraRefusals are what Droid 1.31.0 ends a turn with on a custom
// Azure AI Foundry model signed in with Microsoft Entra ID, when the
// credential it is set to use gives it no token: its default chain
// (recorded), a configured client id, a service principal (refused, or not
// all set), a managed or workload identity, the Azure CLI (refused, or not
// installed); the others from its bundle's strings.
var droidEntraRefusals = []string{
	"Could not acquire a Microsoft Entra ID token from the default credential chain (service principal via AZURE_* env vars, Workload Identity, Managed Identity, or Azure CLI `az login`). Configure one of these credentials and ensure the identity has the Cognitive Services User role on the Azure AI Foundry resource.",
	"Could not acquire a Microsoft Entra ID token for the configured azure.clientId (Azure CLI fallback is disabled when azure.clientId is set). Configure a matching Service Principal, Workload Identity, or user-assigned Managed Identity with the Cognitive Services User role on the Azure AI Foundry resource.",
	"Azure Service Principal authentication failed to acquire a Microsoft Entra ID token. Verify AZURE_TENANT_ID, AZURE_CLIENT_ID, and AZURE_CLIENT_SECRET or AZURE_CLIENT_CERTIFICATE_PATH, and ensure the service principal has the Cognitive Services User role on the Azure AI Foundry resource.",
	"Azure Service Principal credentials are incomplete. Set AZURE_TENANT_ID (or azure.tenantId), AZURE_CLIENT_ID (or azure.clientId), AZURE_CLIENT_SECRET or AZURE_CLIENT_CERTIFICATE_PATH, ensure the service principal has the Cognitive Services User role on the Azure AI Foundry resource, and try again.",
	"Azure Service Principal credentials are incomplete. Set AZURE_CLIENT_SECRET or AZURE_CLIENT_CERTIFICATE_PATH, ensure the service principal has the Cognitive Services User role on the Azure AI Foundry resource, and try again.",
	"Azure Managed Identity / Workload Identity could not acquire a Microsoft Entra ID token. Confirm this host has an Azure Managed Identity (set azure.clientId or AZURE_CLIENT_ID for a user-assigned identity) or Workload Identity env vars (AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_FEDERATED_TOKEN_FILE), and that the identity has the Cognitive Services User role on the Azure AI Foundry resource.",
	"The Azure CLI (az) was not found. Install it and sign in with `az login`, or switch azure.entraCredential to `managed-identity` or `service-principal`, then try again.",
	"The Azure CLI could not get a Microsoft Entra ID token. Sign in with `az login` (add `--tenant` for another tenant) and ensure the signed-in identity has the Cognitive Services User role on the Azure AI Foundry resource, then try again.",
}

// droidEntraUnder is what Droid draws under a turn's Entra error, as
// recorded: its hint, its status row and its input box.
const droidEntraUnder = "\n\n   If this persists, verify your custom model configuration in settings.\n\n" +
	" Auto (Med) · allow reversible commands                  azure-standin (Medium)\n" +
	"╭──────────────────────────────────────╮\n│ >                                    │\n╰──────────────────────────────────────╯\n? for help"

// droidSays is text as Droid's conversation draws a system message at
// width columns: "●" and the text, its rows wrapped under the text.
func droidSays(text string, width int) string {
	var rows []string
	row := "●  "
	for _, w := range strings.Fields(text) {
		if len(row)+len(w) > width && strings.TrimSpace(row) != "●" {
			rows = append(rows, strings.TrimRight(row, " "))
			row = "   "
		}
		row += w + " "
	}
	return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
}

// droidKeyRefused is whether screen reads, as noteHarnessHealth reads it
// with prog here, as prog refusing its key.
func droidKeyRefused(screen, prog string) bool {
	return harnessKeyRefusedBy(harnessHealthTail(screen, harnessRowsFor(prog)), prog)
}

// Recorded in Docker at 120 and 80 columns (its service answered by a
// stand-in, no Azure credential anywhere): a turn ended on the default
// chain's error after "BYOK Error: ", and the same error, bare, as Droid
// draws it on starting with that model chosen.
func TestDroidsRefusedEntraCredentialAsRecorded(t *testing.T) {
	for _, name := range []string{"droid-azure-entra", "droid-azure-entra-80", "droid-azure-entra-start"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !droidKeyRefused(string(raw), "droid") {
			t.Errorf("%s: its refused Entra credential was not read", name)
		}
		if droidKeyRefused(string(raw), "claude") {
			t.Errorf("%s: read as another agent's refused key", name)
		}
	}
}

// Each is its refused credential, after "BYOK Error: " or bare, wherever its
// rows break (a row may end on a sentence's full stop), with or without the
// backticks around its commands.
func TestDroidsRefusedEntraCredentialIsAKeyRefusal(t *testing.T) {
	for _, text := range droidEntraRefusals {
		for _, said := range []string{"BYOK Error: " + text, "BYOK Error: " + strings.ReplaceAll(text, "`", ""), text} {
			for width := 80; width <= 240; width += 3 {
				screen := "   say hi\n\n" + droidSays(said, width) + droidEntraUnder
				if !droidKeyRefused(screen, "droid") {
					t.Errorf("at %d columns, not read as a refused key:\n%s", width, screen)
					break
				}
			}
		}
	}
}

// Its timeouts are a network fault, not a refusal; and the same words run
// on, cut short, quoted, in an answer, typed at the prompt, or under
// another agent are not it.
func TestDroidsRefusedEntraCredentialIsItsOwnOnly(t *testing.T) {
	text := droidEntraRefusals[0]
	for _, c := range []struct{ prog, screen, why string }{
		{"droid", droidSays("BYOK Error: Microsoft Entra ID authentication timed out acquiring a token for Azure AI Foundry. Check network access, IMDS/Workload Identity, or `az login`, then try again.", 120), "its default chain timed out"},
		{"droid", droidSays("BYOK Error: Microsoft Entra ID authentication timed out acquiring a token for the configured azure.clientId. Check network access to login.microsoftonline.com or IMDS/Workload Identity and try again.", 120), "its client id timed out"},
		{"droid", droidSays("BYOK Error: Azure Service Principal authentication timed out acquiring a Microsoft Entra ID token. Check network access to login.microsoftonline.com and try again.", 120), "its service principal timed out"},
		{"droid", droidSays("BYOK Error: Azure Managed Identity / Workload Identity timed out acquiring a Microsoft Entra ID token. Verify IMDS (169.254.169.254) or Workload Identity federation is reachable and try again.", 120), "its managed identity timed out"},
		{"droid", droidSays("BYOK Error: The Azure CLI timed out getting a Microsoft Entra ID token. Check that `az account get-access-token --scope https://ai.azure.com/.default` completes without prompting, then try again.", 120), "the Azure CLI timed out"},
		{"droid", droidSays("BYOK Error: "+text+" So I set AZURE_CLIENT_ID and it works now.", 120), "run on into an agent's words"},
		{"droid", droidSays(text+" That is what it printed.", 120), "bare, run on"},
		{"droid", droidSays("BYOK Error: Could not acquire a Microsoft Entra ID token from the default credential chain.", 120), "only its first words"},
		{"droid", droidSays("Droid printed BYOK Error: "+text, 120), "quoted in an answer"},
		{"droid", "   \"BYOK Error: " + text + "\"", "a quoted string"},
		{"droid", "> BYOK Error: " + text, "typed at the prompt"},
		{"droid", droidSays("The Azure CLI could not get a token, so I ran az login and it worked.", 120), "an answer about the Azure CLI"},
		{"claude", droidSays("BYOK Error: "+text, 120), "under another agent"},
	} {
		screen := "   say hi\n\n" + c.screen + droidEntraUnder
		if droidKeyRefused(screen, c.prog) {
			t.Errorf("%s (%s): read as a refused key:\n%s", c.prog, c.why, screen)
		}
	}
}

// droidOIDCRefusals are what Droid 1.33.0 says when a custom model signing
// in through Computer OIDC is turned away: its identity token refused (by
// its key, 401; by its setup, 403), the gateway token it got already
// expired, that token refused by the BYOK gateway, and no issuer to mint
// one. Each is taken from Droid 1.33.0's binary strings, not a recorded
// screen; each is a whole string there, its HTTP code written into it.
var droidOIDCRefusals = []string{
	// From Droid 1.33.0's binary strings: its identity token refused for its key.
	"Prem rejected Computer OIDC identity token minting (HTTP 401). Check that FACTORY_API_KEY is valid and bound to this Computer.",
	// From Droid 1.33.0's binary strings: the gateway token it got already expired.
	"The configured token broker returned an already-expired gateway token.",
	// From Droid 1.33.0's binary strings: its identity token refused for its setup.
	"Prem rejected Computer OIDC identity token minting (HTTP 403). Verify that Computer OIDC is enabled for your organization, the configured audience is allowlisted, FACTORY_API_KEY is bound to this Computer, and its owner has a verified email.",
	// From Droid 1.33.0's binary strings: the exchanged token refused by the gateway.
	"The BYOK gateway rejected the token exchanged via Computer OIDC. Check the token broker claims, scope, and gateway authorization policy, then try again.",
	// From Droid 1.33.0's binary strings: no issuer to mint its token.
	"Computer OIDC issuer is not configured or temporarily unavailable on Prem. Contact your administrator.",
}

// Each is its refused credential, after "BYOK Error: " or bare, wherever its
// rows break, as the Entra ones are.
func TestDroidsRefusedOIDCCredentialIsAKeyRefusal(t *testing.T) {
	for _, text := range droidOIDCRefusals {
		for _, said := range []string{"BYOK Error: " + text, text} {
			for width := 80; width <= 240; width += 3 {
				screen := "   say hi\n\n" + droidSays(said, width) + droidEntraUnder
				if !droidKeyRefused(screen, "droid") {
					t.Errorf("at %d columns, not read as a refused key:\n%s", width, screen)
					break
				}
			}
		}
	}
}

// Its network faults are not a refusal; and the same words run on, cut
// short, with another code, quoted, in an answer or a doc line, typed at the
// prompt, or under another agent are not it; nor is Droid's own screen.
func TestDroidsRefusedOIDCCredentialIsItsOwnOnly(t *testing.T) {
	text := droidOIDCRefusals[0]
	for _, c := range []struct{ prog, screen, why string }{
		{"droid", droidSays("BYOK Error: Timed out minting a Computer OIDC identity token from Prem. Check network connectivity to Prem and try again.", 120), "minting timed out"},
		{"droid", droidSays("BYOK Error: Network error while exchanging the Computer OIDC token at the configured token broker. Check broker connectivity and try again.", 120), "the broker unreachable"},
		{"droid", droidSays("BYOK Error: Prem rejected Computer OIDC identity token minting (HTTP 500). Check that FACTORY_API_KEY is valid and bound to this Computer.", 120), "another code"},
		{"droid", droidSays("BYOK Error: "+text+" So I set a new FACTORY_API_KEY and it works now.", 120), "run on into an agent's words"},
		{"droid", droidSays(droidOIDCRefusals[4]+" That is what it printed.", 120), "bare, run on"},
		{"droid", droidSays("BYOK Error: The configured token broker returned an already-expired", 120), "only its first words"},
		{"droid", droidSays("Droid printed BYOK Error: "+text, 120), "quoted in an answer"},
		{"droid", droidSays("The docs say: \"The BYOK gateway rejected the token exchanged via Computer OIDC.\" when the broker claims are wrong.", 120), "a quoted doc line"},
		{"droid", "   \"BYOK Error: " + text + "\"", "a quoted string"},
		{"droid", "> " + droidOIDCRefusals[1], "typed at the prompt"},
		{"droid", droidSays("If the Computer OIDC issuer is not configured, contact your administrator.", 120), "an answer about the issuer"},
		{"claude", droidSays("BYOK Error: "+text, 120), "under another agent"},
		{"droid", droidSays("Hello! How can I help you today?", 120), "Droid's own answer"},
	} {
		screen := "   say hi\n\n" + c.screen + droidEntraUnder
		if droidKeyRefused(screen, c.prog) {
			t.Errorf("%s (%s): read as a refused key:\n%s", c.prog, c.why, screen)
		}
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", "droid-free-usage.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if droidKeyRefused(string(raw), "droid") {
		t.Error("Droid's recorded screen read as a refused key")
	}
}
