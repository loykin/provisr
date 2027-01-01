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

// An entry with args has no command. Its list must be shown and saved as it is.
const ARGS = ['sh', '-c', 'sleep 60', 'two words', '', '"quoted"']
for (const [tab, edit, save, name, create, read, spec] of [
  ['Processes', 'Edit process', 'Save & restart', 'args-process', 'register', 'processes/args-process/spec', { args: ARGS }],
  ['Jobs', 'Edit job', 'Save & restart job', 'args-job', 'jobs', 'jobs/args-job', { args: ARGS }],
  ['CronJobs', 'Edit cronjob', 'Save & restart schedule', 'args-cron', 'cronjobs', 'cronjobs/args-cron',
    { schedule: '@every 1h', job_template: { name: 'args-cron', args: ARGS } }],
] as const) {
  test(`${tab}: args survive an edit`, async ({ page }) => {
    const token = await page.evaluate(() => localStorage.getItem('provisr_token'))
    const headers = { Authorization: `Bearer ${token}` }
    const created = await page.request.post(`/api/${create}`, { headers, data: { name, ...spec } })
    expect(created.ok(), await created.text()).toBeTruthy()

    await page.getByRole('button', { name: tab, exact: true }).click()
    await page.getByRole('row').filter({ hasText: name }).getByRole('button', { name: edit }).click()
    await expect(page.getByLabel('Command', { exact: true })).toHaveValue(JSON.stringify(ARGS).replaceAll('","', '", "'))
    await page.getByLabel('Environment', { exact: true }).fill('CHANGED=1')
    await page.getByRole('button', { name: save }).click()
    await expect(page.getByRole('button', { name: save })).toHaveCount(0, { timeout: 15_000 })

    const saved = await (await page.request.get(`/api/${read}`, { headers })).json()
    const { command, args, env } = saved.job_template ?? saved
    expect({ command, args, env }).toEqual({ command: '', args: ARGS, env: ['CHANGED=1'] })
  })
}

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
