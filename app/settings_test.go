package main

import (
	"encoding/json"
	"testing"
)

func TestUserSettingsNormalize(t *testing.T) {
	def := defaultSettings()

	if got := (UserSettings{}).normalize(); got != def {
		t.Fatalf("empty settings = %+v, want defaults %+v", got, def)
	}
	if got := (UserSettings{Theme: "chartreuse", NodeLibrary: "floaty"}).normalize(); got != def {
		t.Fatalf("junk settings = %+v, want defaults %+v", got, def)
	}
	if def.NodeLibrary != LibraryDocked {
		t.Fatalf("default nodeLibrary = %q, want docked", def.NodeLibrary)
	}
	want := UserSettings{Theme: "light", DeploymentBackend: BackendDocker, NodeLibrary: LibraryMenu, Tooltips: TooltipsOff, Scratchboard: ScratchboardStoreOn, TimeZone: TimeZoneUTC, TerminalTheme: TerminalAlwaysDark}
	if got := want.normalize(); got != want {
		t.Fatalf("valid settings = %+v, want %+v (unchanged)", got, want)
	}

}

// Keeping Scratchboard boards is allowed unless the account explicitly said "off".
func TestScratchboardDefaultOn(t *testing.T) {
	for _, stored := range []string{"", "on", "OFF", "no", "0", "false"} {
		if got := (UserSettings{Scratchboard: stored}).normalize().Scratchboard; got != ScratchboardStoreOn {
			t.Errorf("scratchboard %q normalised to %q, want on", stored, got)
		}
	}
	if got := (UserSettings{Scratchboard: ScratchboardStoreOff}).normalize().Scratchboard; got != ScratchboardStoreOff {
		t.Errorf("scratchboard off normalised to %q", got)
	}
	if got := defaultSettings().Scratchboard; got != ScratchboardStoreOn {
		t.Errorf("default scratchboard %q, want on", got)
	}
}

// The terminal follows the theme unless the account asked for it always dark; every other
// value, and none, is follow.
func TestTerminalThemeDefaultFollow(t *testing.T) {
	for _, stored := range []string{"", "light", "DARK", "always", "follow"} {
		if got := (UserSettings{TerminalTheme: stored}).normalize().TerminalTheme; got != TerminalFollowTheme {
			t.Errorf("terminalTheme %q normalised to %q, want follow", stored, got)
		}
	}
	if got := (UserSettings{TerminalTheme: TerminalAlwaysDark}).normalize().TerminalTheme; got != TerminalAlwaysDark {
		t.Errorf("terminalTheme dark normalised to %q", got)
	}
	if got := defaultSettings().TerminalTheme; got != TerminalFollowTheme {
		t.Errorf("default terminalTheme %q", got)
	}
}

// Tooltips are on unless the account has actually said otherwise, and every way of
// not saying so has to come out the same. The default being ON is what makes this
// worth its own test: an empty value here is not "off", and a field this UI leans on
// for most of its explanations must not be switched off by a client that predates it,
// a row written before the field existed, or a corrupt one.
func TestTooltipsDefaultOn(t *testing.T) {
	for _, stored := range []string{"", "off ", "no", "false", "0", "ON"} {
		if got := (UserSettings{Tooltips: stored}).normalize().Tooltips; got != TooltipsOn {
			t.Errorf("tooltips %q normalised to %q, want %q", stored, got, TooltipsOn)
		}
	}
	// And the one value that does mean off survives, or the switch does nothing.
	if got := (UserSettings{Tooltips: TooltipsOff}).normalize().Tooltips; got != TooltipsOff {
		t.Errorf("tooltips off normalised to %q", got)
	}

	// A stored row that has never heard of the field reads as on, and an account that
	// turned them off keeps them off across a load.
	app := newTestApp(t)
	u, err := app.store.CreateUser("tips")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := app.store.SetUserSettings(u.ID, `{"nodeLibrary":"docked"}`); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if got := app.userSettingsFor(u.ID).Tooltips; got != TooltipsOn {
		t.Errorf("a row without the field reads as %q, want %q", got, TooltipsOn)
	}
	if err := app.store.SetUserSettings(u.ID, `{"tooltips":"off"}`); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if got := app.userSettingsFor(u.ID).Tooltips; got != TooltipsOff {
		t.Errorf("a stored off reads back as %q", got)
	}
}

// A user's settings persist and are readable back; an untouched user has none.
func TestUserSettingsRoundTrip(t *testing.T) {
	app := newTestApp(t)
	u, err := app.store.CreateUser("jane")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	js, err := app.store.UserSettings(u.ID)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if js != "" {
		t.Fatalf("new user settings = %q, want empty", js)
	}

	if err := app.store.SetUserSettings(u.ID, `{"nodeLibrary":"docked","theme":"forest"}`); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	js, err = app.store.UserSettings(u.ID)
	if err != nil {
		t.Fatalf("re-read settings: %v", err)
	}
	if js != `{"nodeLibrary":"docked","theme":"forest"}` {
		t.Fatalf("settings = %q, want the saved JSON", js)
	}
}

// "Later" on the first-run profile dialog is kept on the account: it survives a reload of
// the settings, normalize leaves it alone, and a later PUT that does not mention it (the
// Settings page saving a theme) does not clear it.
func TestProfileLaterIsRemembered(t *testing.T) {
	app := newTestApp(t)
	u, err := app.store.CreateUser("jane")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if app.userSettingsFor(u.ID).ProfileLater {
		t.Fatal("a new account starts with Later already chosen")
	}
	s := app.userSettingsFor(u.ID)
	s.ProfileLater = true
	if err := app.saveUserSettings(u.ID, s); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := app.userSettingsFor(u.ID)
	if !got.ProfileLater {
		t.Fatal("Later was not remembered")
	}
	// handleUpdateSettings decodes the body over what is stored.
	if err := json.Unmarshal([]byte(`{"theme":"dark"}`), &got); err != nil {
		t.Fatal(err)
	}
	if !got.normalize().ProfileLater {
		t.Fatal("a PUT without profileLater cleared it")
	}
}

// A theme from before Canvas keeps its mode: the light ones become light, the dark ones dark.
func TestOldThemesKeepTheirMode(t *testing.T) {
	for in, want := range map[string]string{
		"glass-light": "light", "solarized": "light", "light": "light",
		"glass-dark": "dark", "midnight": "dark", "synthwave": "dark", "forest": "dark", "dark": "dark",
		"system": "system", "": "system", "chartreuse": "system", // the default
	} {
		if got := (UserSettings{Theme: in}).normalize().Theme; got != want {
			t.Errorf("theme %q normalised to %q, want %q", in, got, want)
		}
	}
}

// Times are local unless the account chose UTC; anything else — an older row, junk — is local.
func TestTimeZoneDefaultLocal(t *testing.T) {
	for in, want := range map[string]string{"": TimeZoneLocal, "local": TimeZoneLocal, "utc": TimeZoneUTC, "UTC": TimeZoneLocal, "gmt": TimeZoneLocal} {
		if got := (UserSettings{TimeZone: in}).normalize().TimeZone; got != want {
			t.Errorf("timeZone %q normalised to %q, want %q", in, got, want)
		}
	}
}
