package admin

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sshrpg/src/domain"
	"sshrpg/src/item"
	"sshrpg/src/persistence"
	"sshrpg/src/repository"
	"sshrpg/src/world"
)

func TestChatCommandsRequireAdminAndDefaultTargetToSender(t *testing.T) {
	handler, manager, characters, _, adminPlayer, userPlayer := testHandler(t)

	adminSession := mustJoin(t, manager, adminPlayer)
	userSession := mustJoin(t, manager, userPlayer)

	if _, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		"/lvl 2",
	); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("non-admin command error = %v", err)
	}

	message, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		"/lvl 2",
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Granted 2 level(s) to Admin Player." {
		t.Fatalf("command response = %q", message)
	}
	persisted, err := characters.FindByFingerprint(
		context.Background(), "SHA256:admin-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Level != 3 || persisted.SkillPoints != 2 {
		t.Fatalf("persisted admin progress = %#v", persisted)
	}
}

func TestStaffGrantsAtLevelCap(t *testing.T) {
	handler, manager, characters, _, adminPlayer, target := testHandler(t)
	mustJoin(t, manager, target)
	ctx := t.Context()
	mustJoin(t, manager, adminPlayer)
	if _, err := handler.ExecuteConsole(ctx, `/lvl 999 "Admin Player"`); err != nil {
		t.Fatal(err)
	}
	exact, err := characters.FindByName(ctx, adminPlayer.Name)
	if err != nil || exact.Level != domain.MaxCharacterLevel || exact.SkillPoints != 999 || exact.Experience != 0 {
		t.Fatalf("exact level grant: %+v, %v", exact, err)
	}
	if _, err := handler.ExecuteConsole(ctx, `/lvl 1000 "Target Player"`); err == nil {
		t.Fatal("level grant overshot the cap")
	}
	if _, err := handler.ExecuteConsole(ctx, `/lvl 998 "Target Player"`); err != nil {
		t.Fatal(err)
	}
	if msg, err := handler.ExecuteConsole(ctx, `/exp 9223372036854775807 "Target Player"`); err != nil || msg != "Target Player reached maximum level 1000." {
		t.Fatalf("XP at level 999: %q, %v", msg, err)
	}
	for _, command := range []string{`/exp 1 "Target Player"`, `/lvl 1 "Target Player"`} {
		if _, err := handler.ExecuteConsole(ctx, command); err == nil {
			t.Fatalf("accepted %s at the cap", command)
		}
	}
	state, err := characters.FindByName(ctx, target.Name)
	if err != nil || state.Level != domain.MaxCharacterLevel || state.SkillPoints != domain.MaxCharacterLevel-1 || state.Experience != 0 {
		t.Fatalf("stored capped progress: %+v, %v", state, err)
	}
}

func TestConsoleCommandsRequireTargetsAndMutateNamedPlayers(t *testing.T) {
	handler, manager, characters, inventories, adminPlayer, userPlayer := testHandler(t)
	mustJoin(t, manager, adminPlayer)
	mustJoin(t, manager, userPlayer)

	if _, err := handler.ExecuteConsole(
		context.Background(), "/exp 125",
	); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("missing console target error = %v", err)
	}
	if _, err := handler.ExecuteConsole(
		context.Background(), `/exp 125 "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.ExecuteConsole(
		context.Background(), `/item "Slime Gel" 5 "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	inventory, err := inventories.FindOrCreate(context.Background(), userPlayer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Items) != 3 ||
		inventory.Items[0].Quantity != 2 ||
		inventory.Items[1].Quantity != 2 ||
		inventory.Items[2].Quantity != 1 {
		t.Fatalf("granted inventory = %#v", inventory.Items)
	}

	if _, err := handler.ExecuteConsole(
		context.Background(), `/tp "Crystal Cave" "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	target, err := manager.FindOnlinePlayer("target player")
	if err != nil {
		t.Fatal(err)
	}
	if target.AreaID != "cave" || target.X != 3 || target.Y != 1 {
		t.Fatalf("area teleport target = %#v", target)
	}
	if _, err := handler.ExecuteConsole(
		context.Background(), `/tpTo "Admin Player" "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	target, err = manager.FindOnlinePlayer("Target Player")
	if err != nil {
		t.Fatal(err)
	}
	if target.AreaID != "meadow" || target.X != 1 || target.Y != 1 {
		t.Fatalf("player teleport target = %#v", target)
	}

	persisted, err := characters.FindByFingerprint(
		context.Background(), "SHA256:user-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Level != 2 || persisted.Experience != 25 ||
		persisted.SkillPoints != 1 ||
		persisted.AreaID != "meadow" || persisted.X != 1 || persisted.Y != 1 {
		t.Fatalf("persisted target = %#v", persisted)
	}
}

func TestOnlyAdminsPromoteAndModeratorsCanRunOtherCommands(t *testing.T) {
	handler, manager, characters, _, adminPlayer, userPlayer := testHandler(t)
	adminSession := mustJoin(t, manager, adminPlayer)
	userSession := mustJoin(t, manager, userPlayer)

	message, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/promote "Target Player"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Promoted Target Player to moderator." {
		t.Fatalf("promotion response = %q", message)
	}
	promoted, err := manager.FindOnlinePlayer("Target Player")
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Role != domain.CharacterRoleModerator {
		t.Fatalf("live promoted role = %q", promoted.Role)
	}
	persisted, err := characters.FindByFingerprint(
		context.Background(), "SHA256:user-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Role != domain.CharacterRoleModerator {
		t.Fatalf("persisted promoted role = %q", persisted.Role)
	}

	if _, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		"/lvl 1",
	); err != nil {
		t.Fatalf("moderator command failed: %v", err)
	}
	message, err = handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		"/m Maintenance begins soon",
	)
	if err != nil {
		t.Fatalf("moderator server message failed: %v", err)
	}
	if message != "Server message sent." {
		t.Fatalf("server message response = %q", message)
	}
	for _, session := range []world.Session{adminSession, userSession} {
		announcement := <-session.Chats
		if announcement.Type != world.ChatMessageServer ||
			announcement.PlayerName != "Server" ||
			announcement.Message != "Maintenance begins soon" {
			t.Fatalf("server announcement = %#v", announcement)
		}
	}
	if _, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		`/promote "Admin Player"`,
	); !errors.Is(err, ErrAdminRequired) {
		t.Fatalf("moderator promotion error = %v", err)
	}
	for _, command := range []string{
		`/ban "Admin Player"`,
		`/unban "Admin Player"`,
	} {
		if _, err := handler.ExecuteChat(
			context.Background(),
			userPlayer.ID,
			userSession.Token,
			userPlayer.Name,
			command,
		); !errors.Is(err, ErrAdminRequired) {
			t.Fatalf("moderator command %q error = %v", command, err)
		}
	}
	if _, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		`/kick "Admin Player"`,
	); err == nil || !strings.Contains(err.Error(), "cannot kick administrators") {
		t.Fatalf("moderator kicked admin: %v", err)
	}
	message, err = handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		`/kick "Target Player"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Kicked Target Player." {
		t.Fatalf("kick response = %q", message)
	}
	select {
	case reason := <-userSession.Kicked:
		if reason != "You were kicked from the game." {
			t.Fatalf("kick reason = %q", reason)
		}
	default:
		t.Fatal("kicked moderator did not receive a disconnect reason")
	}
	if _, err := manager.FindOnlinePlayer("Target Player"); !errors.Is(
		err, world.ErrPlayerNotOnline,
	) {
		t.Fatalf("kicked player remained online: %v", err)
	}
}

func TestAdminBanDisconnectsPersistsAndUnbanWorksOffline(t *testing.T) {
	handler, manager, characters, _, adminPlayer, userPlayer := testHandler(t)
	adminSession := mustJoin(t, manager, adminPlayer)
	userSession := mustJoin(t, manager, userPlayer)

	message, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/ban "Target Player"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Banned Target Player." {
		t.Fatalf("ban response = %q", message)
	}
	select {
	case reason := <-userSession.Kicked:
		if reason != "This account has been permanently banned." {
			t.Fatalf("ban reason = %q", reason)
		}
	default:
		t.Fatal("banned player did not receive a disconnect reason")
	}
	persisted, err := characters.FindByFingerprint(
		context.Background(), "SHA256:user-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !persisted.Banned {
		t.Fatal("ban was not persisted")
	}

	message, err = handler.ExecuteConsole(
		context.Background(), `/unban "target player"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Unbanned Target Player." {
		t.Fatalf("unban response = %q", message)
	}
	persisted, err = characters.FindByFingerprint(
		context.Background(), "SHA256:user-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Banned {
		t.Fatal("unban was not persisted")
	}
}

func TestPendingAdmissionUsesCurrentBanAndRole(t *testing.T) {
	h, manager, accounts, _, _, _ := testHandler(t)
	ctx := t.Context()
	char, err := accounts.Create(ctx, repository.CreateCharacterParams{
		Name: "Σcout", KeyFingerprint: "SHA256:scout", PublicKeyType: "ssh-ed25519", PublicKey: "scout",
	})
	if err != nil {
		t.Fatal(err)
	}
	// The SSH login has loaded an unbanned user, but has not entered the world.
	pending := world.Player{ID: char.ID, Name: char.Name, Role: char.Role}
	if _, err := h.ExecuteConsole(ctx, `/ban ςCOUT`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Admit(ctx, pending); !errors.Is(err, ErrAccountBanned) {
		t.Fatalf("admission after offline ban = %v, want ErrAccountBanned", err)
	}
	if _, err := manager.FindOnlinePlayerByID(char.ID); !errors.Is(err, world.ErrPlayerNotOnline) {
		t.Fatalf("banned account is not offline: %v", err)
	}
	if _, err := h.ExecuteConsole(ctx, `/unban σcout`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.UpdateRole(ctx, char.ID, domain.CharacterRoleModerator); err != nil {
		t.Fatal(err)
	}
	session, err := h.Admit(ctx, pending)
	if err != nil {
		t.Fatal(err)
	}
	if role, ok := manager.AuthenticatedRole(char.ID, session.Token); !ok || role != domain.CharacterRoleModerator {
		t.Fatalf("reconnected with stale access: role=%s authorized=%v", role, ok)
	}
}

// Pause after the admission read, before the world has a session to disconnect.
type pausedAdmission struct {
	repository.CharacterRepository
	accessRead, banResolved, resume chan struct{}
}

func (p *pausedAdmission) AccessByID(ctx context.Context, id int64) (domain.CharacterRole, bool, error) {
	role, banned, err := p.CharacterRepository.AccessByID(ctx, id)
	close(p.accessRead)
	select {
	case <-p.resume:
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	return role, banned, err
}

func (p *pausedAdmission) FindByName(ctx context.Context, name string) (*domain.Character, error) {
	char, err := p.CharacterRepository.FindByName(ctx, name)
	close(p.banResolved)
	return char, err
}

func TestBanDisconnectsAdmissionAlreadyInProgress(t *testing.T) {
	h, manager, accounts, _, _, char := testHandler(t)
	p := &pausedAdmission{
		CharacterRepository: accounts,
		accessRead:          make(chan struct{}), banResolved: make(chan struct{}), resume: make(chan struct{}),
	}
	h.characters = p
	type admission struct {
		session world.Session
		err     error
	}
	joined := make(chan admission, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		session, err := h.Admit(ctx, world.Player{ID: char.ID, Name: char.Name})
		joined <- admission{session, err}
	}()
	select {
	case <-p.accessRead:
	case result := <-joined:
		t.Fatalf("admission ended before access check: %v", result.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	ban := make(chan error, 1)
	go func() {
		_, err := h.ExecuteConsole(ctx, `/ban "Target Player"`)
		ban <- err
	}()
	select {
	case <-p.banResolved:
	case err := <-ban:
		t.Fatalf("ban ended before resolving target: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(p.resume)
	result := <-joined
	if result.err != nil {
		t.Fatal(result.err)
	}
	if err := <-ban; err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.AuthenticatedRole(char.ID, result.session.Token); ok {
		t.Fatal("login overlapping ban retained a live session")
	}
	select {
	case reason := <-result.session.Kicked:
		if !strings.Contains(reason, "banned") {
			t.Fatalf("disconnect reason = %q", reason)
		}
	default:
		t.Fatal("overlapping admission was not disconnected by the ban")
	}
}

func TestAdminCanPromoteModeratorToAdministrator(t *testing.T) {
	handler, manager, characters, _, adminPlayer, userPlayer := testHandler(t)
	adminSession := mustJoin(t, manager, adminPlayer)
	mustJoin(t, manager, userPlayer)

	if _, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/promote "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	message, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/promote "Target Player" admin`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Promoted Target Player to admin." {
		t.Fatalf("admin promotion response = %q", message)
	}
	promoted, err := manager.FindOnlinePlayer("Target Player")
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Role != domain.CharacterRoleAdmin {
		t.Fatalf("live promoted role = %q", promoted.Role)
	}
	persisted, err := characters.FindByFingerprint(
		context.Background(), "SHA256:user-command",
	)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Role != domain.CharacterRoleAdmin {
		t.Fatalf("persisted promoted role = %q", persisted.Role)
	}

	if _, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/promote "Target Player" owner`,
	); err == nil || !strings.Contains(err.Error(), "moderator or admin") {
		t.Fatalf("invalid promotion role error = %v", err)
	}
}

func TestMaintenanceModeAllowsOnlyStaffConnections(t *testing.T) {
	handler, manager, _, _, adminPlayer, userPlayer := testHandler(t)
	adminSession := mustJoin(t, manager, adminPlayer)
	userSession := mustJoin(t, manager, userPlayer)

	if _, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		"/maintenance on",
	); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("user maintenance command error = %v", err)
	}
	if _, err := handler.ExecuteChat(
		context.Background(),
		adminPlayer.ID,
		adminSession.Token,
		adminPlayer.Name,
		`/promote "Target Player"`,
	); err != nil {
		t.Fatal(err)
	}
	message, err := handler.ExecuteChat(
		context.Background(),
		userPlayer.ID,
		userSession.Token,
		userPlayer.Name,
		"/maintenance on",
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Maintenance mode enabled." || !handler.MaintenanceEnabled() {
		t.Fatalf(
			"maintenance response = %q, enabled = %v",
			message, handler.MaintenanceEnabled(),
		)
	}
	for _, session := range []world.Session{adminSession, userSession} {
		announcement := <-session.Chats
		if announcement.Type != world.ChatMessageServer ||
			announcement.Message !=
				"Maintenance mode enabled. New player connections are paused." {
			t.Fatalf("maintenance announcement = %#v", announcement)
		}
	}
	if handler.AllowsConnection(nil) {
		t.Fatal("maintenance allowed character creation")
	}
	if handler.AllowsConnection(&domain.Character{
		Role: domain.CharacterRoleUser,
	}) {
		t.Fatal("maintenance allowed a user connection")
	}
	for _, role := range []domain.CharacterRole{
		domain.CharacterRoleModerator,
		domain.CharacterRoleAdmin,
	} {
		if !handler.AllowsConnection(&domain.Character{Role: role}) {
			t.Fatalf("maintenance rejected %s connection", role)
		}
	}

	message, err = handler.ExecuteConsole(
		context.Background(), "/maintenance off",
	)
	if err != nil {
		t.Fatal(err)
	}
	if message != "Maintenance mode disabled." ||
		handler.MaintenanceEnabled() ||
		!handler.AllowsConnection(nil) {
		t.Fatalf(
			"disabled maintenance response = %q, enabled = %v",
			message, handler.MaintenanceEnabled(),
		)
	}
}

func TestConsoleReportsEachLineAndRequiresSlashPrefix(t *testing.T) {
	handler, manager, _, _, adminPlayer, _ := testHandler(t)
	mustJoin(t, manager, adminPlayer)
	var output strings.Builder
	err := handler.RunConsole(
		context.Background(),
		strings.NewReader(
			"lvl 1 \"Admin Player\"\n"+
				"/lvl 1 \"Admin Player\"\n"+
				"/m Welcome to the realm\n",
		),
		&output,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "commands must begin with /") ||
		!strings.Contains(output.String(), "Granted 1 level(s) to Admin Player.") ||
		!strings.Contains(output.String(), "Server message sent.") {
		t.Fatalf("console output = %q", output.String())
	}
}

func mustJoin(t *testing.T, manager *world.Manager, char *domain.Character) world.Session {
	t.Helper()
	session, err := manager.JoinContext(context.Background(), world.Player{
		ID: char.ID, Name: char.Name, Role: char.Role,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func testHandler(t *testing.T) (
	*Handler,
	*world.Manager,
	repository.CharacterRepository,
	repository.InventoryRepository,
	*domain.Character,
	*domain.Character,
) {
	t.Helper()
	database, err := persistence.OpenSQLite(filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	characters := repository.NewCharacterRepository(database.ORM())
	inventories := repository.NewInventoryRepository(database.ORM())
	ctx := context.Background()
	adminPlayer, err := characters.Create(ctx, repository.CreateCharacterParams{
		KeyFingerprint: "SHA256:admin-command",
		PublicKeyType:  "ssh-ed25519",
		PublicKey:      "admin-key",
		Name:           "Admin Player",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := characters.UpdateRole(
		ctx, adminPlayer.ID, domain.CharacterRoleAdmin,
	); err != nil {
		t.Fatal(err)
	}
	adminPlayer.Role = domain.CharacterRoleAdmin
	userPlayer, err := characters.Create(ctx, repository.CreateCharacterParams{
		KeyFingerprint: "SHA256:user-command",
		PublicKeyType:  "ssh-ed25519",
		PublicKey:      "user-key",
		Name:           "Target Player",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inventories.FindOrCreate(ctx, adminPlayer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := inventories.FindOrCreate(ctx, userPlayer.ID); err != nil {
		t.Fatal(err)
	}

	items, err := item.NewItems([]item.Definition{{
		ID: "slime_gel", Name: "Slime Gel",
		Type: item.TypeMaterial, MaxStack: 2,
	}})
	if err != nil {
		t.Fatal(err)
	}
	areas, err := world.NewAreas([]world.AreaDefinition{
		{
			ID: "meadow", Name: "Meadow",
			Layout: []string{"#####", "#...#", "#####"},
			Spawn:  world.Point{X: 1, Y: 1},
		},
		{
			ID: "cave", Name: "Crystal Cave",
			Layout: []string{"#####", "#...#", "#####"},
			Spawn:  world.Point{X: 3, Y: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, player := range []*domain.Character{adminPlayer, userPlayer} {
		if err := characters.SaveCheckpoint(ctx, player.ID, domain.CharacterCheckpoint{
			AreaID: "meadow", X: i + 1, Y: 1, Level: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	manager := world.NewPersistent(areas, items, nil, nil, characters)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	return New(characters, inventories, items, manager),
		manager, characters, inventories, adminPlayer, userPlayer
}
