// The editor's model: the draft the form holds, the JSCalendar object it posts,
// and the two-step delete. Out of the component so it can be tested without a
// browser:
//
//   node --test web/src/ui/calendarEditor.test.mjs
//
// The properties it posts are the ones CalendarEvent/set accepts, and the test
// pins them by name: a model that invented one would be refused by the server with
// a sentence the form could not explain.
import assert from 'node:assert/strict'
import test from 'node:test'

import {
  alertChoices,
  applyFailure,
  deleteStep,
  draftFromEvent,
  newDraft,
  newDraftAt,
  payloadFromDraft,
  validateDraft,
} from './calendarEditor.ts'

test('clicking an empty slot opens a one-hour draft on that day', () => {
  const draft = newDraft('2026-06-02', 'Europe/Berlin')

  assert.equal(draft.id, null)
  assert.equal(draft.start, '2026-06-02T09:00')
  assert.equal(draft.end, '2026-06-02T10:00')
  assert.equal(draft.allDay, false)
  assert.equal(draft.timeZone, 'Europe/Berlin')
  assert.equal(draft.title, '')
})

test('a timed draft becomes the JSCalendar object the method accepts', () => {
  const draft = {
    ...newDraft('2026-06-02', 'Europe/Berlin'),
    title: 'Quartalsplanung',
    description: 'Zahlen mitbringen',
    location: 'Raum Elbe',
    start: '2026-06-02T09:00',
    end: '2026-06-02T11:00',
  }
  const payload = payloadFromDraft(draft, '3')

  assert.deepEqual(payload.calendarIds, { '3': true })
  assert.equal(payload.title, 'Quartalsplanung')
  assert.equal(payload.description, 'Zahlen mitbringen')
  assert.deepEqual(payload.locations, { '1': { '@type': 'Location', name: 'Raum Elbe' } })
  assert.equal(payload.start, '2026-06-02T09:00:00')
  assert.equal(payload.duration, 'PT2H')
  assert.equal(payload.timeZone, 'Europe/Berlin')
  assert.equal(payload.showWithoutTime, false)
  // A property the server has no column for must not be invented here.
  for (const forbidden of ['uid', 'privacy', 'participants', 'recurrenceOverrides']) {
    assert.equal(forbidden in payload, false, `${forbidden} was posted`)
  }
})

test('an all-day draft is a LocalDate with no zone', () => {
  const draft = {
    ...newDraft('2026-06-02', 'Europe/Berlin'),
    title: 'Feiertag',
    allDay: true,
    start: '2026-06-02T00:00',
    end: '2026-06-03T00:00',
  }
  const payload = payloadFromDraft(draft, '3')

  assert.equal(payload.start, '2026-06-02')
  assert.equal(payload.showWithoutTime, true)
  assert.equal(payload.timeZone, null)
  assert.equal(payload.duration, 'P1D')
})

test('a chosen repeat becomes one recurrence rule, and none clears it', () => {
  const weekly = { ...newDraft('2026-06-02', 'UTC'), title: 'Standup', repeat: 'weekly' }
  assert.deepEqual(payloadFromDraft(weekly, '3').recurrenceRules, [
    { '@type': 'RecurrenceRule', frequency: 'weekly' },
  ])

  const none = { ...newDraft('2026-06-02', 'UTC'), title: 'Standup', repeat: 'none' }
  assert.deepEqual(payloadFromDraft(none, '3').recurrenceRules, [])
})

test('a rule the five choices cannot say is left alone', () => {
  const draft = { ...newDraft('2026-06-02', 'UTC'), title: 'Standup', repeat: 'keep' }
  assert.equal('recurrenceRules' in payloadFromDraft(draft, '3'), false)
})

test('a stored event opens as a draft and closes as the same object', () => {
  const stored = {
    id: '9',
    '@type': 'Event',
    uid: 'series@plmail.test',
    title: 'Standup',
    description: 'kurz',
    start: '2026-06-02T09:00:00',
    duration: 'PT30M',
    timeZone: 'Europe/Berlin',
    showWithoutTime: false,
    locations: { '1': { '@type': 'Location', name: 'Raum Elbe' } },
    recurrenceRules: [{ '@type': 'RecurrenceRule', frequency: 'weekly' }],
    alerts: {
      'display/-PT10M': {
        '@type': 'Alert',
        action: 'display',
        trigger: { '@type': 'OffsetTrigger', offset: '-PT10M' },
      },
    },
  }

  const draft = draftFromEvent(stored)
  assert.equal(draft.id, '9')
  assert.equal(draft.title, 'Standup')
  assert.equal(draft.start, '2026-06-02T09:00')
  assert.equal(draft.end, '2026-06-02T09:30')
  assert.equal(draft.repeat, 'weekly')
  assert.deepEqual(draft.alerts, ['display/-PT10M'])

  const payload = payloadFromDraft(draft, '3')
  assert.equal(payload.start, stored.start)
  assert.equal(payload.duration, stored.duration)
  assert.equal(payload.timeZone, stored.timeZone)
  assert.deepEqual(payload.locations, stored.locations)
  assert.deepEqual(payload.alerts, stored.alerts)
})

test('a rule with more than a frequency offers "keep" rather than simplifying it', () => {
  const draft = draftFromEvent({
    title: 'Every other week',
    start: '2026-06-02T09:00:00',
    duration: 'PT1H',
    recurrenceRules: [
      { '@type': 'RecurrenceRule', frequency: 'weekly', interval: 2, count: 10 },
    ],
  })
  assert.equal(draft.repeat, 'keep')
})

test('an alarm is a key of the map, and the six common offsets are offered', () => {
  const choices = alertChoices({
    alerts: {
      'display/-PT10M': {
        '@type': 'Alert',
        action: 'display',
        trigger: { '@type': 'OffsetTrigger', offset: '-PT10M' },
      },
      'display/abs:2026-06-02T07:00:00Z': {
        '@type': 'Alert',
        action: 'display',
        trigger: { '@type': 'AbsoluteTrigger', when: '2026-06-02T07:00:00Z' },
      },
    },
  })

  const keys = choices.map((choice) => choice.key)
  // A key is "action/offset", the reference's own shape (AlertReader::keyFor).
  assert.deepEqual(keys.slice(0, 6), [
    'display/PT0S',
    'display/-PT5M',
    'display/-PT10M',
    'display/-PT30M',
    'display/-PT1H',
    'display/-P1D',
  ])
  // An alarm that arrived from somewhere else is kept and can be unticked, not
  // silently dropped: its key is what a delivery record names.
  assert.ok(keys.includes('display/abs:2026-06-02T07:00:00Z'))
  assert.equal(choices.find((choice) => choice.key === 'display/-PT10M').checked, true)
  assert.equal(choices.find((choice) => choice.key === 'display/-PT1H').checked, false)
})

test('a ticked offset becomes an alarm, and unticking everything clears them', () => {
  const draft = { ...newDraft('2026-06-02', 'UTC'), title: 'Standup', alerts: ['display/-PT10M'] }
  assert.deepEqual(payloadFromDraft(draft, '3').alerts, {
    'display/-PT10M': {
      '@type': 'Alert',
      action: 'display',
      trigger: { '@type': 'OffsetTrigger', offset: '-PT10M' },
    },
  })

  const quiet = { ...draft, alerts: [] }
  assert.deepEqual(payloadFromDraft(quiet, '3').alerts, {})
})

test('what the form refuses before it posts', () => {
  const base = { ...newDraft('2026-06-02', 'Europe/Berlin'), title: 'Kickoff' }

  assert.deepEqual(validateDraft(base), [])
  assert.deepEqual(validateDraft({ ...base, title: '   ' }), [
    { field: 'title', message: 'The event needs a title.' },
  ])
  assert.deepEqual(validateDraft({ ...base, end: '2026-06-02T08:00' }), [
    { field: 'end', message: 'The end must not come before the start.' },
  ])
  assert.deepEqual(validateDraft({ ...base, timeZone: '' }), [
    { field: 'timeZone', message: 'Choose a time zone for the event.' },
  ])
  const allDay = { ...base, allDay: true, start: '2026-06-02T00:00', end: '2026-06-02T00:00' }
  assert.deepEqual(validateDraft(allDay), [
    { field: 'end', message: 'An all-day event needs at least one day.' },
  ])
})

test('deleting an event asks first', () => {
  assert.equal(deleteStep('idle', 'ask'), 'confirming')
  assert.equal(deleteStep('confirming', 'cancel'), 'idle')
  // A second press of the same button does not undo the question.
  assert.equal(deleteStep('confirming', 'ask'), 'confirming')
})

test('a new event is filed on the calendar the form names', () => {
  const draft = newDraft('2026-06-02', 'Europe/Berlin', '3')

  assert.equal(draft.calendarId, '3')
  assert.deepEqual(payloadFromDraft(draft, '9').calendarIds, { '3': true })
})

test('a slot clicked on the grid becomes a draft of exactly that length', () => {
  const draft = newDraftAt('2026-06-02T13:30', '2026-06-02T14:00', 'Europe/Berlin', '3')

  assert.equal(draft.id, null)
  assert.equal(draft.start, '2026-06-02T13:30')
  assert.equal(payloadFromDraft(draft, '3').duration, 'PT30M')
})

test('a stored event opens on its own calendar', () => {
  const draft = draftFromEvent({ id: '9', calendarIds: { '4': true }, title: 'Standup', start: '2026-06-02T09:00:00' })

  assert.equal(draft.calendarId, '4')
})

test('a refused save keeps every typed value and says which field it refused', () => {
  const typed = {
    ...newDraft('2026-06-02', 'Europe/Berlin', '3'),
    title: 'Quartalsplanung',
    start: '2026-06-02T13:00',
    end: '2026-06-02T13:30',
    description: 'Zahlen mitbringen',
    repeat: 'weekly',
  }

  const failure = applyFailure(
    typed,
    { error: 'Those times do not work.', properties: ['start'] },
    'The event could not be saved.',
  )

  // The values the person typed are the ones the form keeps holding.
  assert.deepEqual(failure.draft, typed)
  assert.equal(failure.draft.title, 'Quartalsplanung')
  assert.equal(failure.draft.description, 'Zahlen mitbringen')
  assert.equal(failure.draft.repeat, 'weekly')
  // And the reason sits beside the field it is about.
  assert.deepEqual(failure.problems, [{ field: 'start', message: 'Those times do not work.' }])
})

test('a refusal that names no field is still one sentence to read', () => {
  const draft = newDraft('2026-06-02', 'UTC', '3')

  const failure = applyFailure(draft, { error: 'The server is busy.' }, 'The event could not be saved.')
  assert.deepEqual(failure.problems, [{ field: '', message: 'The server is busy.' }])

  const noBody = applyFailure(draft, null, 'The event could not be saved.')
  assert.deepEqual(noBody.problems, [{ field: '', message: 'The event could not be saved.' }])
  assert.deepEqual(noBody.draft, draft)
})
