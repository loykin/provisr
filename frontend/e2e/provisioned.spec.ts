import { expect, test } from '@playwright/test'
import { ADMIN_PASSWORD, ADMIN_USERNAME, API_PROCESS_NAME, INLINE_PROCESS_NAME } from './env'

const LOCKED_HINT = /Defined in the main config file/

test.beforeEach(async ({ page }) => {
  await page.goto('')
  await page.getByLabel('Username').fill(ADMIN_USERNAME)
  await page.getByLabel('Password').fill(ADMIN_PASSWORD)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { name: 'Processes' })).toBeVisible()
})

test('a process declared in [[processes]] is marked as from the config file and locks edit/unregister', async ({ page }) => {
  const row = page.getByRole('row').filter({ hasText: INLINE_PROCESS_NAME })
  await expect(row.getByText('config file', { exact: true })).toBeVisible()

  const lockedButtons = row.getByRole('button', { name: LOCKED_HINT })
  await expect(lockedButtons).toHaveCount(2) // Edit + Unregister
  for (const button of await lockedButtons.all()) {
    await expect(button).toBeDisabled()
  }
})

test('a process registered through the API is not marked and stays fully editable', async ({ page }) => {
  const row = page.getByRole('row').filter({ hasText: API_PROCESS_NAME })
  await expect(row.getByText('config file', { exact: true })).toHaveCount(0)

  await expect(row.getByRole('button', { name: 'Edit process' })).toBeEnabled()
  await expect(row.getByRole('button', { name: 'Unregister process' })).toBeEnabled()
})

// The fields of the edit panels only work inside a DataBodyTemplate; without one
// the whole page is replaced by an error.
test('a process can be edited', async ({ page }) => {
  const row = page.getByRole('row').filter({ hasText: API_PROCESS_NAME })
  await row.getByRole('button', { name: 'Edit process' }).click()
  await expect(page.getByLabel('Command', { exact: true })).toHaveValue(/sleep 5/)
  await page.getByLabel('Priority', { exact: true }).fill('7')
  await page.getByRole('button', { name: 'Save & restart' }).click()
  await expect(page.getByRole('button', { name: 'Save & restart' })).toHaveCount(0, { timeout: 15_000 })
  await expect(row.getByText('running')).toBeVisible()
})

for (const [tab, create, edit, fields] of [
  ['Jobs', 'Create Job', 'Edit job', { Name: 'e2e-job', Command: 'sleep 60' }],
  ['CronJobs', 'Create CronJob', 'Edit cronjob', { Name: 'e2e-cron', Schedule: '@every 1h', Command: 'true' }],
] as const) {
  test(`${tab}: the edit panel opens`, async ({ page }) => {
    await page.getByText(tab, { exact: true }).click()
    await page.getByRole('button', { name: create }).click()
    for (const [label, value] of Object.entries(fields)) {
      await page.getByLabel(label, { exact: true }).fill(value)
    }
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await page.getByRole('row').filter({ hasText: fields.Name }).getByRole('button', { name: edit }).click()
    await expect(page.getByLabel('Command', { exact: true })).toHaveValue(fields.Command)
  })
}
