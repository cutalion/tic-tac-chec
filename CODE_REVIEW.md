# Code Review: tic-tac-chec

**Date:** 2026-06-09
**Branch:** `006-profile-stats-view`
**Method:** Five parallel `code-critic` reviewers covering independent subsystems
(engine + bot, web server, persistence, terminal clients, frontend). Top-severity
findings were spot-checked directly against the source.

## Summary

The architecture is in good shape — the channel-based CSP design is sound, SQL queries
are parameterized, ONNX tensors are cleaned up, and the WebSocket layer has careful
stale-socket guards. The real problems cluster in three places:

1. A broken config default that silently disables production logging.
2. Two security-relevant defaults on the public deployment (`ttc.ctln.pw`).
3. A value-receiver bug in the TUI model.

**Meta-note:** The branch is named `006-profile-stats-view` but the profile/stats API
is **not implemented yet** — only specs exist. This review covers what is actually on
disk; the authenticated profile/stats authorization checks could not be reviewed.

---

## Critical

### 1. Logging is silently off by default in production
`internal/web/config/config.go:35-36`

The `Logging` struct uses `envDefault:"true"` tags, but this project uses
`sethvargo/go-envconfig`, which only reads defaults from inside the `env:` tag
(e.g. `env:"LOG_ENABLED, default=true"`). `envDefault` is a `caarlos0/env` convention
and is **ignored**, so `LogEnabled` falls back to the zero value `false`.

With `internal/observability/otel.go` gating stderr output on
`stderrOn := cfg == nil || cfg.LogEnabled`, an unset `LOG_ENABLED` means **no stderr
logs at all** — the opposite of the documented `// default true`. Commit `7b03166`
("fix env tags for go-envconfig") fixed exactly this tag style on the other fields but
missed this struct.

```go
// Current (broken):
type Logging struct {
	OtelEnabled bool `env:"OTEL_ENABLED" envDefault:"false"`
	LogEnabled  bool `env:"LOG_ENABLED" envDefault:"true"`
}
// Fix:
type Logging struct {
	OtelEnabled bool `env:"OTEL_ENABLED, default=false"`
	LogEnabled  bool `env:"LOG_ENABLED, default=true"`
}
```

**Verified directly.**

### 2. TUI: `executeMove` mutates a copy
`internal/ui/model.go:248`

`func (m Model) executeMove(...)` has a **value receiver**, and the caller at line 231
discards the result (nothing is returned). So `m.LastErrorMessage = err.Error()` and
`m.SelectedPiece = nil` are written to a copy and lost. In local mode, an illegal move
shows no error and the stale selection persists into the next render. It only "works"
today because `Game` and `Cursor` are pointers, so those mutations happen to stick.

Caller:
```go
m.executeMove(*m.SelectedPiece, *m.Cursor.BoardCursor)
return m, m.nextCmd()
```

**Verified directly** (receiver confirmed at `model.go:248`).

---

## Security (public deployment at ttc.ctln.pw)

### 3. `ALLOWED_ORIGINS` defaults to `*` — opens WebSockets to any origin (CSRF)
`internal/web/config/config.go:12`, `internal/web/api/handlers.go:110,127,162`

The default `AllowedOrigins []string env:"ALLOWED_ORIGINS, default=*"` is passed straight
into `websocket.AcceptOptions{OriginPatterns: a.allowedOrigins}`. coder/websocket matches
patterns with `path.Match` against the Origin host, and `path.Match("*", "evil.com")`
returns `true` (no separators in a bare host). So under the default config, **any
cross-origin page can open a game WebSocket** (CSRF). The library's own docs warn about
exactly this. The default should be empty/locked-down; the deployment must set a concrete
origin list.

### 4. Wildcard `*` in CORS disables CORS headers entirely
`internal/web/router/cors.go:16-27`

The same `*` does the *opposite* for the HTTP API: the handler loops looking for
`r.Header.Get("Origin") == "*"`, which never matches a real browser Origin, so no
`Access-Control-Allow-Origin` header is ever emitted (yet OPTIONS still returns 204).
One value, two bugs in opposite directions: it opens WS to everyone while closing CORS to
everyone.

### 5. Session tokens written to logs
`internal/web/api/auth.go:16`, `internal/web/router/router.go:14`

Auth accepts the long-lived session token via `?token=` (needed because browsers can't
set `Authorization` on WebSocket handshakes), but `chi/middleware.Logger` logs the full
`RequestURI` (path + query) for every request. So bearer tokens are written in plaintext
to server logs — and likely to Caddy's access logs upstream. Redact the query in the log
formatter, or move the token to a cookie for the handshake.

**Verified directly** (`Query().Get("token")` at auth.go:16; `middleware.Logger` at
router.go:14).

---

## Major

### Persistence

- **`rows.Err()` never checked** — `internal/web/persistence/sqlite/games.go:132-148`
  (`LoadActive`) and `bots.go:51-67` (`LoadBots`). `rows.Next()` returning false can mean
  end-of-rows *or* an iteration error; the loops fall through to `return ..., nil` with no
  `rows.Err()` check, so a transient read error returns a silently truncated list as
  success. **Verified** (neither file references `rows.Err`).

- **`Finish` does not update `updated_at`** — `games.go:54-58,115-120`. The `Finish` test
  docstring documents the postcondition "UpdatedAt updated (== endedAt)", but
  `finishGameSQL` is `SET winner = ?, state = ?, ended_at = ?, status = 'finished'` —
  `updated_at` is left stale, so a finished game's `updated_at` predates its `ended_at`.
  The test doesn't assert it, so the divergence is silent.

### Terminal clients / UI

- **`OpponentDisconnectedMsg` is produced but never handled** — `internal/ui/model.go:90-99`.
  `waitForUpdates` returns `OpponentDisconnectedMsg{}` when the Updates channel closes, but
  `Update` has no `case` for it, so it falls through to `return m, nil`. Per the file's own
  contract ("Must be returned from every Update path in online mode, otherwise the model
  stops receiving messages and the UI freezes"), this halts the listen loop with no
  user-visible notice.

### Bot / MCTS

- **MCTS prior renormalization** — `internal/bot/mcts.go:110-158`. `priors := maskedSoftmax(...)`
  is computed over all `legal`, but a child is only appended if `child.game.Move(...)`
  succeeds (else `continue`). When any move is skipped, the surviving children's priors no
  longer sum to 1, biasing PUCT exploration. Cannot trigger with the current engine (every
  legal action should succeed), but it's unguarded and silent. Either trust `legalActions`
  and let an error surface, or renormalize after building children.

- **"Expanded-but-childless non-terminal" node** — `internal/bot/mcts.go:118-122`. If
  `expand` produces zero children because every legal move was skipped (not because `legal`
  was empty), the node is left non-terminal with no children; `selectLeaf` returns it again
  forever. Unguarded invariant: "expanded ⇒ terminal or has children" is assumed but not
  enforced.

### Frontend

- **Emoji-picker `keydown` listener leak** — `internal/web/static/app.js:1584-1598`.
  `dismissOnEscape` is added every time the picker opens but only removed when Escape is
  actually pressed; closing via the button again (`existing.remove()`) or click-outside
  leaves the `keydown` listener attached permanently, and each reopen stacks another.
  Compounded by `renderGameArea` (app.js:954) destroying the picker DOM on every render
  while the listeners outlive the removed node.

- **Stale `app.js` after deploy** — `internal/web/static/sw.js:1` + `index.html:191`.
  `app.js`/`style.css` are cached under content-agnostic keys, busted only by a manual
  `CACHE_NAME` bump (`ttc-shell-v10`). A deploy that changes `app.js` without bumping the
  version serves returning users stale script. The hashed-asset discipline used for icons
  (`-v2`) is not applied to `app.js`/`style.css`.

- **Service worker fire-and-forget cache writes** — `sw.js:58-68`. `cache.put(event.request,
  copy)` runs outside `event.waitUntil`, so the SW can be killed before the clone is stored
  and writes are silently dropped.

- **Template injection risk (confirm)** — `internal/web/router/pages/index.html:25-27,181`.
  `__ANALYTICS_ENABLED__`, `__POSTHOG_KEY__`, `__POSTHOG_HOST__`, `__REACTION_EMOJIS__` are
  interpolated server-side into a `<script>` block. If the Go side does naive
  `strings.Replace` rather than JSON-marshaling, a value containing `</script>` or a quote
  breaks out of the script context. `window.__reactionEmojis = __REACTION_EMOJIS__;` is the
  highest-risk one. Confirm the substitution is JSON-encoded.

---

## Minor

### Web server

- **Duplicated room restoration** — `internal/web/app/restore.go:16-79` vs
  `internal/web/room/registry.go:102-185`. `buildRoomFromGame`/`playerFor` and
  `Restore`/`playerFor` are near-identical; the `playerFor` methods are character-for-character
  the same. They will drift. Consolidate into a single shared builder.

- **ONNX sessions leaked on partial init failure** — `internal/web/bots/bots.go:50-57`. If
  the loop creates several bots and a later `bot.New` fails, the function `return nil`s
  without calling `Destroy()` on the already-constructed `*bot.Model`s, leaking ORT sessions
  (`Model.Destroy()` exists). Init-time and rare, but a real leak; defer-cleanup the
  accumulated models on the error path.

- **`UnavailableReason` is a mutable package-level global** — `internal/web/bots/bots.go:22`.
  Written as a side effect of `Init`, read later in `api/handlers.go:48`. Shared mutable
  state that would race if `Init` were ever called concurrently or re-run. Prefer returning
  it and storing it on the `API`.

- **Dropped `Encode` errors** — `internal/web/api/handlers.go:24,35,42,84`.
  `json.NewEncoder(w).Encode(...)` return values are dropped, so a serialization failure is
  invisible (no log). Other code in the repo logs such failures. At least log.

### Persistence

- **`time.Now()` not forced to UTC at capture** — `users.go:30,38`, `games.go:82-83`.
  `createdAt := time.Now()` keeps a local-zone value in the returned struct, differing in
  `Location()` from the UTC value that round-trips through the DB (the tests' `.UTC()`/
  `.Truncate()` calls are the smell). Capture `time.Now().UTC()`.

- **`NewGame` calls `time.Now()` twice** — `games.go:75-86`. `CreatedAt: time.Now(),
  UpdatedAt: time.Now()` gives a fresh game `UpdatedAt != CreatedAt` by a few microseconds.
  Capture `now := time.Now()` once.

- **`Get` INNER JOIN conflates absent user with broken player link** — `users.go:24`. A
  `users` row with no `players` row returns `ErrNotFound` rather than the user, masking a
  data-integrity bug as not-found.

- **`Mcts_Sims` non-idiomatic naming** — `bots.go:15`. Go convention is `MCTSSims`/`MctsSims`;
  the underscore in an exported identifier is inconsistent with every other field.

- **Receiver-name shadowing** — `players.go:42-43`. `s := userID.String` reuses `s` (the
  store receiver name) for a throwaway string; `ByBot` avoids this with `userIDNS`/`botIDNS`,
  so the two methods are internally inconsistent.

- **`NewStore` panics on empty path** — `store.go:23-24`. Returns `(*Store, error)` but
  `panic`s for the empty-path case instead of returning an error, mixing two failure idioms.
  (Recently-added fail-fast guard, but inconsistent with the signature.)

### Wire / observability

- **`MarshalJSON` panics on unknown enums** — `internal/wire/game.go:97-105,166-175,188-197,
  210-223`. The marshal paths `panic` on unrecognized `GameStatus`/color/kind values while
  the symmetric `Unmarshal` paths return errors. A corrupt in-memory enum crashes the server
  during serialization.

- **`fanout.Enabled` vs per-handler level** — `internal/observability/slog_fanout.go:19-26`.
  `Handle` unconditionally calls every sub-handler without re-checking `Enabled`, so a
  sub-handler with a higher level threshold still receives records below its level. Harmless
  for the current Info-level setup; worth a comment noting the fan-out-to-all semantics.

### Engine / bot

- **`fetchEnvInt` is dead code** — `internal/bot/model.go:267-274`. Never called, and
  `n, _ := strconv.Atoi(val)` returns `0` (not `defaultValue`) on malformed input — a
  silent-failure footgun if ever wired up. Remove it.

- **`Infer`/`InferWithValue` duplication** — `internal/bot/model.go:52-119`. Near-identical;
  `Infer` even creates the value tensor it discards (lines 68-74). `Infer` could call
  `InferWithValue` and drop the value.

- **`playLoop` defaults `botColor` to White** — `internal/bot/model.go:228-258`. Overwritten
  only on `PairedEvent`; safe only because `PairedEvent` is assumed to arrive before any
  move-requiring `SnapshotEvent`. Deserves a comment or an explicit "unpaired" sentinel.

- **`maybeTurnPawnDirection` hardcodes initial directions** — `engine/game.go:266-283`.
  Duplicates the per-color mapping already written literally in `NewGame` (lines 142-143);
  the rule lives in two places and must be kept in sync by hand.

- **`Board.Find` relies on value equality of `*Piece`** — `engine/board.go:12-29`.
  `*boardPiece == *piece` matches by struct value, correct only because every `{Color,Kind}`
  pair is unique. The capture-to-hand invariant is really about pointer identity; worth a
  comment or a pointer-based comparison.

- **`checkGameOver` reads `g.Turn` for the winner** — `engine/game.go:243-264`. Couples win
  detection to the fact that `Turn` hasn't flipped yet (called before `nextTurn()` at line
  178). A future refactor moving `nextTurn()` earlier would silently invert winner detection.
  A `checkWin(color Color)` signature would make the contract explicit.

### Terminal clients

- **`Reconnect` channel close branch unreachable** — `internal/game/room.go:156-159`. The
  `case player, ok := <-r.Reconnect: if !ok { continue }` guards against a closed channel,
  but nothing ever closes `r.Reconnect`. Dead defensiveness.

- **`ws/mapper.go:25` reacts to `OpponentDisconnectedEvent`, which the Room never emits** —
  `internal/game/room.go` only sends `OpponentAwayEvent` on disconnect. The disconnect-event
  vocabulary is split across two never-meeting names; the mapper case is dead.

- **TODO in `reconnect`** — `internal/game/room.go:344`. `p.Commands = commands // TODO:
  should we close the old commands channel?` — the old channel is abandoned on every
  reconnect. Benign today (the SSH handler closes it elsewhere), but the relied-upon
  invariant is undocumented.

### Frontend

- **Unguarded `JSON.parse(event.data)`** — `app.js:530,604`. A malformed frame throws inside
  the listener and is swallowed by the browser with no recovery (unlike `loadScore`, which
  guards).

- **`error` handler doesn't trigger reconnect** — `app.js:565`. A connection that errors
  without firing `close` leaves the client stuck in `connecting`.

- **`reconnectAttempt` grows unbounded** — `app.js:1346-1355`. Only reset by `resetReconnect()`
  on `open`; no maximum attempt count across a long outage.

- **Client token written to URL hash / history** — `app.js:1395`. `navigateToRoom` puts the
  token in `#clientId=...` via `pushState`; `ensureClientToken` strips it only on the *next*
  `init()`, so it lingers in history and is exposed to anything reading `location.hash`
  (e.g. PostHog autocapture).

- **Offline navigation fallback can resolve to `undefined`** — `sw.js:75-77`.
  `caches.match("/")` with no `|| Response.error()` guard if `/` was never cached.

- **`hand-panel:last-child` selector bug** — `style.css:863-869`. `renderGameArea` appends
  the emoji button / rematch area *after* the bottom hand panel, so `.hand-panel:last-child`
  never matches when those exist, silently dropping the intended `margin-top`. Use
  `:last-of-type` or an explicit class.

- **Dead code** — `rematchButton` (app.js:1646-1652) never called; `navigate`'s `replace`
  option (app.js:1398) never passed `true`.

### Accessibility (index.html)

- **Theme toggle missing `aria-pressed`** — `index.html:121`. Screen-reader users can't tell
  the current theme; label is static while the icon flips.

- **Difficulty `radiogroup` not keyboard-navigable as a group** — `index.html:130-135`.
  `<button role="radio">` elements have no roving `tabindex` or arrow-key handling; only
  `click` is wired.

---

## Nits / housekeeping

- **`engine` test gaps**: no test wins along either diagonal (the anti-diagonal index math
  `b[i][BoardSize-i-1]` at `board.go:83` is untested); no test of pawn reversal through the
  real `Move` path (tests call `nextTurn()` directly); no capture→hand→re-drop assertion on
  `PieceInHand`/`PieceOnBoard`.
- **Stale `TODO(human)`** above already-implemented code — `internal/bot/mcts.go:49-55`.
- **Redundant composite-literal type names** — `internal/web/room/room.go:60-62`
  (`Participant{...}` inside `[2]Participant{...}`); `gofmt -s` flags it.
- **`Lines()` aliases rows but copies columns/diagonals** — `engine/board.go:60-89`. Harmless
  for read-only win-checking, surprising if a caller ever mutated a returned `Line`.
- **`localGame()` vs `online()`** — `internal/ui/model.go:326`. `localGame()` used once where
  `!m.online()` would read identically to the rest of the file.
- **Stale worktree** — `.worktrees/006-oauth-signup/` duplicates the whole tree and shows an
  older layout (`cmd/web/store/` before it moved to `internal/web/persistence/sqlite/`).
  `git worktree remove` it if that branch is done.
- **`bot/training/.venv`** is in the tree — confirm it's gitignored.

---

## Cross-cutting insight

Three of the four worst findings share one root cause: **Go's zero values silently
absorbing mistakes.**

- The ignored `envDefault` tag doesn't error — `false` is a valid bool.
- The value-receiver `executeMove` doesn't error — mutating a copy is legal.
- The unhandled `OpponentDisconnectedMsg` doesn't error — `switch` falls through.

This is the flip side of Go's "zero value is useful" philosophy: misconfigurations degrade
silently instead of crashing. Standard defenses:

1. Log the **resolved config** at startup (so a wrong default is visible).
2. Run `staticcheck` — it flags the value-receiver mutation as **SA4005**.
3. Use an exhaustiveness linter for message/enum `switch` statements.

## Suggested first fixes

1. `internal/web/config/config.go:35-36` — the `Logging` env tags (one line).
2. `internal/ui/model.go:248` — `executeMove`'s receiver (`func (m *Model)`).
3. `internal/web/config/config.go:12` + `cors.go` — lock down the `ALLOWED_ORIGINS` default.
4. `internal/web/api/auth.go` / logging — stop tokens reaching access logs.
