const { test, expect } = require("playwright/test");
const { randomBytes } = require("node:crypto");

const baseURL = "http://127.0.0.1:" + (process.env.PORT || 8080);
const password = "A quiet move on d4 ♞";

test.use({
  baseURL, viewport: { width: 1366, height: 820 }, colorScheme: "dark",
  serviceWorkers: "block", // Let Playwright intercept the failed sign-out request.
});

async function submit(page, name, secret) {
  const form = page.getByRole("dialog");
  await form.getByLabel("Username", { exact: true }).fill(name);
  await form.getByLabel("Password", { exact: true }).fill(secret);
  await form.locator("button[type=submit]").click();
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
    await submit(phone, username, "too short");
    await expect(phone.getByRole("dialog").getByRole("alert")).toContainText("15");
    await phone.getByRole("button", { name: "Show password" }).click();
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

test("account forms fit small phones, landscape, and desktop", async ({ page }) => {
  await page.goto("/");
  for (const [width, height] of [[320, 568], [568, 320], [390, 844], [1366, 820]]) {
    await page.setViewportSize({ width, height });
    for (const label of ["Sign up", "Sign in"]) {
      await page.getByRole("button", { name: label, exact: true }).click();
      const dialog = page.getByRole("dialog");
      await expect(dialog).toBeVisible();
      await page.evaluate(() => document.fonts.ready);
      await expect(page.locator("#auth-username")).toBeFocused();
      expect(await dialog.evaluate((el) =>
        el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight &&
        document.body.scrollWidth <= window.innerWidth
      )).toBe(true);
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
