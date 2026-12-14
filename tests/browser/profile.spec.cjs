const { test, expect } = require("playwright/test");

test.use({
  baseURL: "http://127.0.0.1:" + (process.env.PORT || 8080),
  locale: "en-US",
  serviceWorkers: "block",
});

function record(wins, finished) {
  return { wins, finished, winRate: finished ? wins / finished : 0 };
}

function matchup(whiteWins, whiteGames, blackWins, blackGames) {
  return {
    ...record(whiteWins + blackWins, whiteGames + blackGames),
    asWhite: record(whiteWins, whiteGames),
    asBlack: record(blackWins, blackGames),
  };
}

test("compare win rates by side, opponent and bot level on a narrow profile", async ({ page }) => {
  const name = "Knight_abcdefghijklmnopq";
  const player = { label: name, ...matchup(1, 1, 0, 2) };
  const guest = { label: "Guest 1", ...matchup(0, 0, 1, 1) };
  const summary = {
    finishedGames: 7, wins: 4, losses: 2, draws: 1, winRate: 4 / 7,
    asWhite: record(3, 4), asBlack: record(1, 3),
    vsHuman: matchup(1, 1, 1, 3), vsPlayers: [player, guest],
    vsBot: matchup(2, 3, 0, 0),
    vsBotByDifficulty: {
      easy: matchup(1, 1, 0, 0), medium: matchup(1, 2, 0, 0), hard: matchup(0, 0, 0, 0),
    },
  };
  const items = [name, guest.label].map((label) => ({
    side: "black", result: label === name ? "draw" : "win", endedAt: "2026-05-01T12:00:00Z", opponent: { kind: "human", label },
  }));
  await page.route("**/api/profile", (route) => route.fulfill({
    json: { createdAt: "2026-04-01T12:00:00Z", summary, history: { items, hasMore: false, nextCursor: null } },
  }));
  await page.goto("/profile");
  await expect(page.locator("#profile-total")).toHaveText("7 finished games");
  await expect(page.locator("#profile-counts dt")).toHaveText(["Win rate", "Wins", "Losses", "Draws"]);
  await expect(page.locator("#profile-counts dd")).toHaveText(["57.1%", "4", "2", "1"]);
  const games = page.getByRole("table", { name: "Games played" });
  const players = page.getByRole("table", { name: "Head to head" });
  const row = (table, name) => table.getByRole("row").filter({
    has: page.getByRole("rowheader", { name, exact: true }),
  });
  for (const table of [games, players]) {
    await expect(table.getByRole("columnheader")).toHaveText([/Win rate/, "Overall", "White", "Black"]);
    for (const side of ["White", "Black"]) {
      await expect(table.getByRole("columnheader", { name: "As " + side })).toBeVisible();
    }
  }
  await expect(games.getByRole("rowheader")).toHaveText(["All games", "People", "Bots", "Easy", "Medium", "Hard"]);
  await expect(row(games, "All games").locator("strong")).toHaveText(["57.1%", "75%", "33.3%"]);
  await expect(row(games, "All games").locator("small")).toHaveText(["4 / 7", "3 / 4", "1 / 3"]);
  await expect(row(games, "People").locator("strong")).toHaveText(["50%", "100%", "33.3%"]);
  await expect(row(games, "Bots").locator("strong")).toHaveText(["66.7%", "66.7%", "—"]);
  await expect(row(games, "Vs Easy bot").locator("strong")).toHaveText(["100%", "100%", "—"]);
  await expect(row(games, "Vs Medium bot").locator("strong")).toHaveText(["50%", "50%", "—"]);
  await expect(row(games, "Vs Hard bot").locator("strong")).toHaveText(["—", "—", "—"]);
  await expect(row(players, name).locator("strong")).toHaveText(["33.3%", "100%", "0%"]);
  await expect(row(players, name).getByRole("cell").last()).toHaveAccessibleName("0% win rate. Won 0 of 2.");
  await expect(row(players, "Guest 1").locator("strong")).toHaveText(["100%", "—", "100%"]);
  await expect(row(players, "Guest 1").getByRole("cell").nth(1)).toHaveAccessibleName("No games");
  await expect(page.locator("#profile-history")).toContainText(name);
  await expect(page.locator("#profile-history")).toContainText("Guest 1");

  await page.evaluate(() => document.fonts.ready);
  for (const width of [320, 375, 414, 1366]) {
    await page.setViewportSize({ width, height: 768 });
    const layout = await page.evaluate(() => {
      const cells = document.querySelectorAll(".profile-breakdown th, .profile-breakdown td, #profile-counts");
      const numbers = document.querySelectorAll(".profile-breakdown td strong, .profile-breakdown td small");
      const columns = Array.from(document.querySelectorAll(".profile-breakdown thead tr"), (row) =>
        Array.from(row.cells, (cell) => Math.round(cell.getBoundingClientRect().right)));
      return {
        overflow: document.documentElement.scrollWidth > innerWidth,
        clipped: Array.from(cells).filter((cell) => cell.scrollWidth > cell.clientWidth + 1).map((cell) => cell.textContent),
        wrapped: Array.from(numbers)
          .filter((n) => n.clientHeight > parseFloat(getComputedStyle(n).lineHeight) + 1)
          .map((n) => n.textContent),
        columns,
      };
    });
    expect(layout.overflow).toBe(false);
    expect(layout.clipped).toEqual([]);
    expect(layout.wrapped).toEqual([]);
    expect(layout.columns[0]).toEqual(layout.columns[1]);
  }
});

test("large records keep counts together and side labels visible while scrolling", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 540 });
  const vsPlayers = Array.from({ length: 25 }, (_, i) => ({
    label: `Guest ${i + 1}`, ...matchup(30, 52, 18, 48),
  }));
  const vsHuman = matchup(750, 1300, 450, 1200);
  const vsBot = matchup(0, 0, 0, 0);
  const summary = {
    finishedGames: 2500, wins: 1200, losses: 1300, draws: 0, winRate: 0.48,
    asWhite: vsHuman.asWhite, asBlack: vsHuman.asBlack, vsHuman, vsPlayers, vsBot,
    vsBotByDifficulty: { easy: vsBot, medium: vsBot, hard: vsBot },
  };
  await page.route("**/api/profile", (route) => route.fulfill({
    json: { createdAt: "2026-04-01T12:00:00Z", summary, history: { items: [], hasMore: false, nextCursor: null } },
  }));
  await page.goto("/profile");
  const players = page.getByRole("table", { name: "Head to head" });
  await expect(players.getByRole("rowheader")).toHaveCount(25);
  await page.evaluate(() => document.fonts.ready);
  const counts = page.locator("#profile-breakdown tbody tr").first().locator("small");
  await expect(counts).toHaveText(["1200 / 2500", "750 / 1300", "450 / 1200"]);
  const singleLine = await counts.evaluateAll((cells) => cells.every((cell) =>
    cell.clientHeight <= parseFloat(getComputedStyle(cell).lineHeight) + 1 && cell.scrollWidth <= cell.clientWidth + 1));
  expect(singleLine).toBe(true);

  await players.getByRole("rowheader", { name: "Guest 14" }).evaluate((el) => el.scrollIntoView({ block: "center" }));
  const title = await page.locator("h1").boundingBox();
  const headers = await players.locator("thead").boundingBox();
  expect(Math.abs(headers.y - title.y - title.height)).toBeLessThan(1);
});

test("a new guest has no head-to-head rows or misleading percentages", async ({ page }) => {
  await page.goto("/profile");
  await expect(page.getByText("No finished games yet.")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Head to head" })).toBeHidden();
  const games = page.getByRole("table", { name: "Games played" });
  await expect(games.locator("tbody strong")).toHaveText(Array(18).fill("—"));
  await expect(page.locator("#profile-counts")).not.toContainText("%");
});
