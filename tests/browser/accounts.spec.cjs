const { test, expect } = require("playwright/test");
const { randomBytes } = require("node:crypto");

const baseURL = "http://127.0.0.1:" + (process.env.PORT || 8080);
const password = "A quiet move on d4 ♞";

test.use({
  baseURL, viewport: { width: 1366, height: 820 }, colorScheme: "dark",
  serviceWorkers: "block", // Let Playwright intercept the failed sign-out request.
});

async function submit(page, name, secret, confirmation = secret) {
  const form = page.getByRole("dialog");
  await form.getByLabel("Username", { exact: true }).fill(name);
  await form.getByLabel("Password", { exact: true }).fill(secret);
  if (await form.getByLabel("Confirm password", { exact: true }).isVisible()) {
    await form.getByLabel("Confirm password", { exact: true }).fill(confirmation);
  }
  await form.locator("button[type=submit]").click();
}

async function changePassword(page, current, next, confirmation = next) {
  const form = page.getByRole("dialog");
  await form.getByLabel("Current password", { exact: true }).fill(current);
  await form.getByLabel("New password", { exact: true }).fill(next);
  await form.getByLabel("Confirm new password", { exact: true }).fill(confirmation);
  await form.getByRole("button", { name: "Save password" }).click();
}

const guestToken = (page) => page.evaluate(() => localStorage.getItem("ttc-client-token"));

test("upgrade a guest, sign in elsewhere and sign out independently", async ({ page, browser, browserName }) => {
  const username = "Rook_" + randomBytes(6).toString("hex");
  const phone = await browser.newPage({
    baseURL, isMobile: browserName !== "firefox", hasTouch: true,
    viewport: { width: 375, height: 667 }, colorScheme: "light",
  });
  try {
    await phone.goto("/profile");
    await phone.getByRole("button", { name: "Sign up" }).click();
    const guest = await guestToken(phone);
    expect(guest).toBeTruthy();
    await submit(phone, username, "1234567");
    await expect(phone.getByRole("dialog").getByRole("alert")).toContainText("8");
    await phone.getByRole("button", { name: "Show password", exact: true }).click();
    await expect(phone.locator("#auth-password")).toHaveAttribute("type", "text");
    await submit(phone, username, password);
    await expect(phone.getByRole("heading", { name: username })).toBeVisible();
    expect(await guestToken(phone)).toBeNull();
    await phone.reload();
    await expect(phone.getByRole("heading", { name: username })).toBeVisible();

    await page.goto("/");
    await page.getByRole("button", { name: "Sign up" }).click();
    const localGuest = await guestToken(page);
    await submit(page, username.toUpperCase(), password);
    await expect(page.getByRole("dialog").getByRole("alert")).toContainText("taken");
    await page.getByRole("dialog").getByRole("button", { name: "Sign in" }).click();
    await expect(page.locator("#auth-password")).toHaveValue("");
    await expect(page.getByLabel("Confirm password", { exact: true })).toBeHidden();
    await submit(page, username, "A different password");
    await expect(page.getByRole("dialog").getByRole("alert")).toContainText("Incorrect username or password");
    await submit(page, username.toLowerCase(), password);
    await expect(page.getByRole("heading", { name: username })).toBeVisible();

    await page.route("**/api/signout", (route) => route.abort());
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByRole("alert")).toContainText("Could not sign out");
    await page.unroute("**/api/signout");
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    expect(await guestToken(page)).toBe(localGuest);
    await phone.reload();
    await expect(phone.getByRole("heading", { name: username })).toBeVisible();

    await phone.getByRole("button", { name: "Go to home page" }).click();
    await phone.context().clearCookies();
    await phone.getByRole("link", { name: "Open profile" }).click();
    await expect(phone.getByRole("dialog").getByRole("alert")).toContainText("expired");
    await expect(phone.locator("#profile-content")).toBeHidden();
    await submit(phone, username, password);
    await expect(phone.getByRole("heading", { name: username })).toBeVisible();
  } finally {
    await phone.close();
  }
});

test("validate account fields and change the password from the profile", async ({ page }) => {
  const username = "2_" + randomBytes(5).toString("hex");
  const original = "eight888";
  const next = "♞".repeat(8);
  await page.goto("/profile");
  const change = page.getByRole("button", { name: "Change password" });
  await expect(change).toBeHidden();
  await page.getByRole("button", { name: "Sign up" }).click();
  const dialog = page.getByRole("dialog");
  const alert = dialog.getByRole("alert");
  for (const invalid of ["_player", "player_"]) {
    await submit(page, invalid, original);
    await expect(alert).toContainText(/start and end/i);
    await expect(dialog.getByLabel("Username", { exact: true })).toBeFocused();
  }
  await submit(page, username, original, "");
  await expect(dialog.getByLabel("Confirm password", { exact: true })).toBeFocused();
  await submit(page, username, original, "different");
  await expect(alert).toContainText("do not match");
  await submit(page, username, original);
  await expect(change).toBeVisible();
  await change.click();
  const current = dialog.getByLabel("Current password", { exact: true });
  await expect(current).toBeFocused();
  await expect(dialog.getByLabel("Username", { exact: true })).toBeHidden();
  await expect(dialog.getByRole("button", { name: "Sign in" })).toBeHidden();
  await changePassword(page, original, "1234567");
  await expect(alert).toContainText("8");
  await changePassword(page, original, next, "different");
  await expect(alert).toContainText("do not match");
  const confirmation = dialog.getByLabel("Confirm new password", { exact: true });
  await expect(confirmation).toBeFocused();
  await dialog.getByRole("button", { name: "Show confirmation" }).click();
  await expect(confirmation).toHaveAttribute("type", "text");
  await expect(current).toHaveAttribute("type", "password");
  await page.keyboard.press("Escape");
  await change.click();
  await expect(current).toHaveValue("");
  await expect(confirmation).toHaveValue("");
  await expect(confirmation).toHaveAttribute("type", "password");
  await changePassword(page, "incorrect", next);
  await expect(alert).toContainText("Incorrect current password");
  await expect(current).toBeFocused();
  await changePassword(page, original, next);
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("status").filter({ hasText: "Password changed" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: username })).toBeVisible();
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByRole("button", { name: "Sign in" }).click();
  await submit(page, username, original);
  await expect(alert).toContainText("Incorrect username or password");
  await submit(page, username, next);
  await expect(change).toBeVisible();

  await change.click();
  await page.context().clearCookies();
  await changePassword(page, next, original);
  await expect(dialog.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await expect(alert).toContainText("expired");
  await expect(dialog.getByLabel("Password", { exact: true })).toHaveValue("");
  await expect(page.locator("#profile-content")).toBeHidden();
});

test("account forms fit small phones, landscape, and desktop", async ({ page }) => {
  await page.goto("/");
  for (const label of ["Sign up", "Sign in", "Change password"]) {
    if (label === "Change password") {
      await page.getByRole("button", { name: "Sign up" }).click();
      await submit(page, "Test_" + randomBytes(6).toString("hex"), password);
    }
    for (const [width, height] of [[320, 568], [568, 320], [390, 844], [1366, 820]]) {
      await page.setViewportSize({ width, height });
      await page.getByRole("button", { name: label, exact: true }).click();
      const dialog = page.getByRole("dialog");
      await expect(dialog).toBeVisible();
      await page.evaluate(() => document.fonts.ready);
      const first = label === "Change password" ? "Current password" : "Username";
      await expect(dialog.getByLabel(first, { exact: true })).toBeFocused();
      expect(await dialog.evaluate((el) =>
        el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight &&
        document.body.scrollWidth <= window.innerWidth
      )).toBe(true);
      if (width > height && height < 510) {
        const tops = await dialog.locator("input:visible").evaluateAll((fields) =>
          fields.map((field) => field.getBoundingClientRect().top)
        );
        expect(new Set(tops).size).toBe(1);
      }
      await expect(dialog.locator("button[type=submit]")).toBeInViewport({ ratio: 1 });
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
    }
  }
});

test("invalid guest links and rejected profile requests are recoverable", async ({ page }) => {
  await page.goto("/#clientId=bad%0Avalue");
  await page.getByRole("button", { name: "Sign up" }).click({ timeout: 5000 });
  expect(new URL(page.url()).hash).toBe("");
  const username = "Pawn_" + randomBytes(6).toString("hex");
  await submit(page, username, password);
  await expect(page.locator("#profile-content")).toBeVisible();
  await page.getByRole("button", { name: "Go to home page" }).click();
  await page.route("**/api/profile", (route) => route.fulfill({ status: 401 }), { times: 1 });
  const resumed = page.waitForResponse("**/api/session");
  await page.getByRole("link", { name: "Open profile" }).click();
  await resumed;
  await expect(page.locator("#profile-content")).toBeHidden();
  await page.getByRole("button", { name: "Retry" }).click({ timeout: 5000 });
  await expect(page.locator("#profile-content")).toBeVisible();
});
