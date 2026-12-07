const { test, expect } = require('@playwright/test')

test.describe('authentication flow', () => {
  test('rejects invalid credentials with the gateway message', async ({ page }) => {
    await page.goto('/guest/login')
    await expect(page.getByPlaceholder('nama@email.com')).toBeVisible()

    await page.getByPlaceholder('nama@email.com').fill('nobody-e2e@example.com')
    await page.locator('input[type="password"]').fill('WrongPassword123!')
    await page.locator('button[type="submit"]').click()

    // services/common/httpx.InvalidCredentials()
    await expect(page.getByText('Email atau password salah.')).toBeVisible()
    await expect(page).toHaveURL(/\/guest\/login$/)
  })

  test('registering a new account lands on the email verification page', async ({ page }) => {
    const email = `e2e-${Date.now()}@example.com`

    await page.goto('/guest/register')
    await expect(page.getByPlaceholder('nama@email.com')).toBeVisible()

    await page.getByPlaceholder('nama@email.com').fill(email)
    await page.getByPlaceholder('Min. 12 karakter').fill('Password123!')
    await page.getByPlaceholder('Ulangi password').fill('Password123!')
    await page.locator('button[type="submit"]').click()

    // Register returns {user, pseudonym} (no session), so the page redirects to
    // the verification instructions.
    await expect(page).toHaveURL(/\/guest\/verify-email/, { timeout: 30_000 })
    await expect(
      page.getByRole('heading', { name: 'Verifikasi Email OLION' })
    ).toBeVisible()
  })
})
