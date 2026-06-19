const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('@playwright/test');

const screenshotDir = path.join('artifacts', 'task-center', 'screenshots');

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  const taskResponse = page.waitForResponse((res) => res.url().includes('/api/v1/tasks?format=json') && res.ok());
  await page.locator("button[onclick*=\"switchTab('task-center')\"]").click();
  await taskResponse;
  await expect(page.locator('#task-center.tab-content.active')).toBeVisible();
  await expect(page.locator('#task-center-result [data-task-group]').first()).toBeVisible();
});

test('renders task center and supports audited interactions', async ({ page }, testInfo) => {
  await expect(page.locator('#task-center-result')).toBeVisible();
  await expect(page.locator('#task-center-result .task-center-filter button')).toHaveCount(6);
  await expect(page.locator('#task-center-action-history')).toBeVisible();
  await expect(page.locator('#task-center-result [data-task-group]')).toHaveCount(3);

  const taskData = await page.evaluate(() => taskCenterLastData);
  expect(taskData.tasks.map((task) => task.type).sort()).toEqual([
    'analytics_cache',
    'cache_governance',
    'comparison_cache',
    'dashboard_summary',
    'database_observability',
    'semantic_index',
    'temporal_graph'
  ]);
  expect(taskData.groups.map((group) => group.id).sort()).toEqual(['ai', 'cache', 'observability']);

  await expect(page.locator('#task-center-diagnostics')).toBeVisible();

  let delayedTasks = false;
  await page.route('**/api/v1/tasks?format=json**', async (route) => {
    if (!delayedTasks) {
      delayedTasks = true;
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
    await route.continue();
  });
  const refreshResponse = page.waitForResponse((res) => res.url().includes('/api/v1/tasks?format=json') && res.ok());
  await page.locator('#task-center button[onclick="loadTaskCenter(true)"]').click();
  await expect(page.locator('#task-center-result')).toContainText(/加载|正在|loading/i);
  await refreshResponse;
  await expect(page.locator('#task-center-result [data-task-group]').first()).toBeVisible();
  await page.unroute('**/api/v1/tasks?format=json**');

  const viewAction = await findAction(page, (action) => action.type === 'view' && action.method === 'GET' && !action.confirm);
  await clickTaskCenterAction(page, viewAction);
  await expect(page.locator('#task-center-action-output')).toContainText(viewAction.action.label);
  await expect(page.locator('#task-center-action-history')).toContainText(viewAction.action.label);

  const clearAction = await findAction(page, (action) => action.type === 'clear' && action.confirm);
  const dialogSeen = page.waitForEvent('dialog').then(async (dialog) => {
    expect(dialog.type()).toBe('confirm');
    await dialog.dismiss();
  });
  await taskActionButton(page, clearAction.key).click();
  await dialogSeen;

  const busyAction = await findAction(page, (action) => action.type === 'view' && action.url.includes('/semantic/index/status'));
  await page.route('**/api/v1/semantic/index/status?format=json**', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 300));
    await route.continue();
  });
  const busyButton = taskActionButton(page, busyAction.key);
  const busyResponse = page.waitForResponse((res) => res.url().includes('/api/v1/semantic/index/status') && res.ok());
  await busyButton.click();
  await expect(busyButton).toBeDisabled();
  await expect(busyButton).toHaveAttribute('aria-busy', 'true');
  await busyResponse;
  await page.unroute('**/api/v1/semantic/index/status?format=json**');

  await expectNoHorizontalOverflow(page);
  fs.mkdirSync(screenshotDir, { recursive: true });
  await page.screenshot({
    path: path.join(screenshotDir, `task-center-${testInfo.project.name}.png`),
    fullPage: true
  });
});

async function findAction(page, predicateSource) {
  return page.evaluate((source) => {
    const predicate = new Function('action', `return (${source})(action);`);
    const tasks = Array.isArray(taskCenterLastData && taskCenterLastData.tasks) ? taskCenterLastData.tasks : [];
    const groups = Array.isArray(taskCenterLastData && taskCenterLastData.groups) ? taskCenterLastData.groups : [];
    for (const task of tasks) {
      for (const action of (Array.isArray(task.actions) ? task.actions : [])) {
        if (predicate(action)) return { action, key: taskCenterActionKey(action) };
      }
    }
    for (const group of groups) {
      for (const action of (Array.isArray(group.actions) ? group.actions : [])) {
        if (predicate(action)) return { action, key: taskCenterActionKey(action) };
      }
    }
    throw new Error('matching task center action not found');
  }, predicateSource.toString());
}

function taskActionButton(page, key) {
  return page.locator(`[data-task-action-key="${String(key).replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"]`).first();
}

async function clickTaskCenterAction(page, actionInfo) {
  const response = page.waitForResponse((res) => res.url().includes(actionInfo.action.url.split('?')[0]));
  await taskActionButton(page, actionInfo.key).click();
  await response;
}

async function expectNoHorizontalOverflow(page) {
  const overflow = await page.evaluate(() => {
    const rootOverflow = document.documentElement.scrollWidth - document.documentElement.clientWidth;
    const clippedButtons = [...document.querySelectorAll('#task-center button')]
      .filter((button) => button.offsetParent !== null && button.scrollWidth > button.clientWidth + 1)
      .map((button) => ({
        text: button.textContent.trim(),
        scrollWidth: button.scrollWidth,
        clientWidth: button.clientWidth
      }));
    return { rootOverflow, clippedButtons };
  });
  expect(overflow.rootOverflow, `document horizontal overflow: ${JSON.stringify(overflow)}`).toBeLessThanOrEqual(1);
  expect(overflow.clippedButtons, `button text overflow: ${JSON.stringify(overflow.clippedButtons)}`).toEqual([]);
}
