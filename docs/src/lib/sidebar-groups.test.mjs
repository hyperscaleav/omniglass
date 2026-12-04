import assert from 'node:assert/strict';
import { test } from 'node:test';
import { groupLabel, isDirectoryLabel } from './sidebar-groups.mjs';

test('a group directory reads as its Title Case label', () => {
  assert.equal(groupLabel('health-and-alarms'), 'Health and Alarms');
  assert.equal(groupLabel('daily-work'), 'Daily Work');
  assert.equal(groupLabel('lab'), 'Lab');
  assert.equal(groupLabel('and-more'), 'And More');
});

test('only a raw directory name counts as one', () => {
  assert.ok(isDirectoryLabel('fleet-setup'));
  assert.ok(isDirectoryLabel('basics'));
  assert.ok(!isDirectoryLabel('Basics'));
  assert.ok(!isDirectoryLabel('MCP tools'));
  assert.ok(!isDirectoryLabel('Overview'));
});
