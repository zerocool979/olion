const { test, expect } = require('@playwright/test')

// Requires a verified, non-privileged account. CI creates one (see
// .github/workflows/ci.yml); locally set E2E_USER_EMAIL/E2E_USER_PASSWORD.
const userEmail = process.env.E2E_USER_EMAIL
const userPassword = process.env.E2E_USER_PASSWORD || 'Password123!'

test.describe('discussion lifecycle', () => {
  test.skip(!userEmail, 'E2E_USER_EMAIL is not set')

  test('a verified user can create, comment on and upvote a discussion', async ({ page }) => {
    const stamp = Date.now()
    const title = `E2E diskusi ${stamp}`
    const body = 'Dibuat oleh uji E2E untuk memverifikasi adapter gateway Go.'
    const comment = `Komentar E2E ${stamp}`

    // ── login ────────────────────────────────────────────────────────────
    await page.goto('/guest/login')
    await page.getByPlaceholder('nama@email.com').fill(userEmail)
    await page.locator('input[type="password"]').fill(userPassword)
    await page.locator('button[type="submit"]').click()

    // /dashboard routes a USER to /user.
    await expect(page).toHaveURL(/\/user$/, { timeout: 45_000 })

    // ── create ───────────────────────────────────────────────────────────
    await page.goto('/user/create')
    await expect(page.getByRole('heading', { name: 'Buat Diskusi' })).toBeVisible()

    await page.getByPlaceholder('Judul diskusi…').fill(title)
    await page.getByPlaceholder('Tuliskan diskusi atau pertanyaanmu di sini…').fill(body)

    // Categories arrive asynchronously; wait for the first real option.
    const categorySelect = page.locator('select').first()
    await expect
      .poll(async () => categorySelect.locator('option').count(), { timeout: 15_000 })
      .toBeGreaterThan(1)
    await categorySelect.selectOption({ index: 1 })

    await page.getByRole('button', { name: 'Post', exact: true }).click()

    await expect(page).toHaveURL(/\/user\/discussions\/[0-9a-f-]{36}$/, { timeout: 30_000 })
    const discussionId = new URL(page.url()).pathname.split('/').pop()

    await expect(page.locator('h1.dd-title')).toHaveText(title)
    await expect(page.getByText(body)).toBeVisible()

    // The author handle must come from the Go `author.handle` field, not the
    // legacy `user.profile.username` that no longer exists.
    await expect(page.locator('.dd-meta__username')).not.toHaveText('Anonim')

    // ── comment ──────────────────────────────────────────────────────────
    await page.getByLabel('Kolom komentar').fill(comment)
    const commentPosted = page.waitForResponse(
      (response) =>
        response.url().includes(`/api/v1/discussions/${discussionId}/comments`) &&
        response.request().method() === 'POST',
      { timeout: 30_000 }
    )
    await page.getByRole('button', { name: 'Kirim Komentar' }).click()

    const commentResponse = await commentPosted
    expect(commentResponse.status()).toBeLessThan(400)
    await expect(page.getByText(comment, { exact: true })).toBeVisible()

    // ── upvote ───────────────────────────────────────────────────────────
    const upvote = page.getByRole('button', { name: 'Upvote diskusi' })
    const voteCount = upvote.locator('.dd-vote__count')
    await expect(voteCount).toHaveText('0')

    const voted = page.waitForResponse(
      (response) =>
        response.url().includes(`/api/v1/discussions/${discussionId}/vote`) &&
        response.request().method() === 'PUT',
      { timeout: 30_000 }
    )
    await upvote.click()

    const voteResponse = await voted
    expect(voteResponse.status()).toBe(200)
    await expect(upvote).toHaveAttribute('aria-pressed', 'true')
    await expect(voteCount).toHaveText('1')
  })
})
