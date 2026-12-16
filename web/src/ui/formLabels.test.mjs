/*
 * The form-label convention (#210), enforced.
 *
 * The product decision: a required field carries no marker at all, and an optional
 * one says "optional", in that case and in that word, in the same place on every
 * screen. The PHP screens this app replaces mark required fields with an asterisk,
 * so the convention is not a detail of one form: it is a rule that a form can
 * quietly break, which is why it is checked from the source rather than trusted.
 *
 * What fails:
 *
 *   1. an asterisk in a label or legend, a `<Required>` marker, or the old
 *      `.account-required` class;
 *   2. any wording for the marker but `optional` — "(optional)", "Optional", "opt."
 *      — because the agreement includes the exact word;
 *   3. a labelled field that does not use the shared `FieldLabel` component, which
 *      is where the word comes from;
 *   4. a field the table below calls required that carries the marker;
 *   5. a field the table below calls optional that carries none;
 *   6. a labelled field that the table does not classify at all, so a new form
 *      cannot join the app without a decision about which fields may be skipped;
 *   7. a screen with optional fields where no field is marked.
 *
 * The table is the inventory written into issue #210. It is a table and not a rule
 * derived from the markup because optionality is a product decision: the save
 * accepting an empty value is evidence, not the definition.
 */
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const src = join(here, '..')

/** The word the marker renders, from the component that renders it. */
const WORD = 'optional'

/** Every field of every form, by the label's own text: 'required' or 'optional'. */
const FIELDS = {
    'auth/AuthGate.tsx': {
        'Email address': 'required',
        Password: 'required',
        'Authentication code': 'required',
        'Your email address': 'required',
        'First name': 'required',
        'Last name': 'required',
        'IMAP host': 'required',
        Port: 'optional',
        Username: 'required',
        'Mail password': 'optional',
    },
    'compose/Composer.tsx': {
        From: 'required',
        To: 'required',
        Cc: 'optional',
        Subject: 'optional',
        Message: 'required',
    },
    'settings/Accounts.tsx': {
        Provider: 'required',
        Label: 'optional',
        'Email address': 'required',
        Username: 'required',
        Host: 'required',
        Port: 'optional',
        Encryption: 'optional',
        Password: 'optional',
        "Does Gmail also receive this account's mail?": 'optional',
        'SMTP host': 'required',
        'SMTP port': 'optional',
        'SMTP encryption': 'optional',
        'Sending username': 'optional',
        'Sending password': 'optional',
    },
    'settings/Ai.tsx': {
        '{feature?.label ?? name}': 'required',
        Dialect: 'required',
        '{addressField(form.provider).label}': 'required',
        'API key': 'optional',
        'Chat model (summaries)': 'optional',
        'Embedding model (search by meaning)': 'optional',
        'Instruction added before a search query': 'optional',
    },
    'settings/Encryption.tsx': {
        'Encryption passphrase': 'required',
        'Repeat the passphrase': 'required',
        'The key': 'required',
        "The key's passphrase": 'optional',
        "The keyring's passphrase": 'required',
        Encrypt: 'required',
        Sign: 'required',
        Wrap: 'required',
        'The recipient': 'required',
        'Their public key': 'required',
    },
    'settings/Filters.tsx': {
        'Applies to': 'required',
        Name: 'required',
        'Sender contains': 'optional',
        'Subject contains': 'optional',
        Attachments: 'optional',
        'Move to': 'optional',
        'Add label': 'optional',
    },
    'settings/Integrations.tsx': {
        'Client ID': 'required',
        'Client secret': 'required',
    },
    'settings/Profile.tsx': {
        'First name': 'required',
        'Last name': 'required',
        Picture: 'optional',
    },
    'settings/Security.tsx': {
        'Current password': 'required',
        'New password': 'required',
        'New password, again': 'required',
        'Six digits from the app': 'required',
        'Current code': 'required',
    },
    'settings/Signature.tsx': {
        'Sign-off': 'optional',
    },
    'settings/Vacation.tsx': {
        'Subject (leave empty to use the sender’s own subject)': 'optional',
        Message: 'required',
        'Answer the same sender again after (days)': 'required',
    },
    'ui/AppPasswords.tsx': {
        'What is it for?': 'required',
    },
    'ui/CalendarEditor.tsx': {
        Title: 'required',
        Calendar: 'required',
        Starts: 'required',
        Ends: 'required',
        'Time zone': 'required',
        Location: 'optional',
        Description: 'optional',
        Repeat: 'required',
    },
}

/** The classes that make a `<label>` a field of a form, with its text and control. */
const LABEL = /<label className="(?:auth-field|composer-field|cal-field)(?:[^"]*)"[^>]*>/g

/** Every .tsx under web/src, as a path relative to it. */
function sources(dir) {
    const found = []
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const path = join(dir, entry.name)
        if (entry.isDirectory()) found.push(...sources(path))
        else if (entry.name.endsWith('.tsx')) found.push(path)
    }
    return found
}

/**
 * The fields of one file: each label's text, and whether it carries the marker.
 *
 * The label's text is its `FieldLabel` child. A label whose first child is a bare
 * `<span>` is reported with a marker of `null`, because that is a form writing its
 * own wording instead of using the component.
 */
function fieldsOf(source, file) {
    const fields = []
    for (const match of source.matchAll(LABEL)) {
        const rest = source.slice(match.index + match[0].length)
        const end = rest.indexOf('</label>')
        const body = end < 0 ? rest : rest.slice(0, end)
        const shared = /^\s*<FieldLabel(\s+optional)?>/.exec(body)
        if (shared) {
            const open = shared[0].indexOf('>')
            const text = normalise(body.slice(open + 1, body.indexOf('</FieldLabel>')))
            fields.push({ text, marked: shared[1] !== undefined, shared: true })
            continue
        }
        const own = /^\s*<span>([^<]*)<\/span>/.exec(body)
        fields.push({
            text: own ? normalise(own[1]) : normalise(body.slice(0, 60)),
            marked: false,
            shared: false,
            where: `${file}: ${normalise(body).slice(0, 70)}`,
        })
    }
    return fields
}

/** One line, one space, no padding: the text a person reads. */
function normalise(text) {
    return text.replace(/\s+/g, ' ').trim()
}

const files = sources(src).map((path) => ({ path, file: relative(src, path).split('\\').join('/') }))

test('no form marks a required field with an asterisk', () => {
    const wrong = []
    for (const { file, path } of files) {
        const source = readFileSync(path, 'utf8')
        if (file === 'ui/FieldLabel.tsx') continue
        // A marker of the old shape: the component, its class, or an asterisk alone
        // in a label or legend.
        if (/<Required\b/.test(source)) wrong.push(`${file}: renders <Required />`)
        if (/account-required|field-required/.test(source)) wrong.push(`${file}: has an asterisk class`)
        if (/>\s*\*\s*</.test(source)) wrong.push(`${file}: carries a bare asterisk in a tag`)
        for (const legend of source.matchAll(/<legend[^>]*>([\s\S]*?)<\/legend>/g)) {
            if (normalise(legend[1]).includes('*')) wrong.push(`${file}: an asterisk in a legend`)
        }
    }
    assert.deepEqual(wrong, [], `the asterisk convention is back:\n${wrong.join('\n')}`)
})

test('the optional marker is one word, in one case', () => {
    const wrong = []
    for (const { file, path } of files) {
        if (file === 'ui/FieldLabel.tsx') continue
        const source = readFileSync(path, 'utf8')
        // The word may only reach a screen through FieldLabel, which renders it.
        for (const match of source.matchAll(/\((?:optional|Optional)\)|Optional\b|\bopt\./g)) {
            wrong.push(`${file}: writes "${match[0]}" instead of the shared marker`)
        }
    }
    assert.deepEqual(wrong, [], `a form has its own wording:\n${wrong.join('\n')}`)
    const component = readFileSync(join(src, 'ui', 'FieldLabel.tsx'), 'utf8')
    assert.match(
        component,
        new RegExp(`export const OPTIONAL_WORD = '${WORD}'`),
        'FieldLabel renders a word other than "optional"',
    )
})

test('every labelled field uses the shared FieldLabel component', () => {
    const wrong = []
    for (const { file, path } of files) {
        if (file === 'ui/FieldLabel.tsx') continue
        for (const field of fieldsOf(readFileSync(path, 'utf8'), file)) {
            if (!field.shared) wrong.push(`${file}: "${field.text}" keeps its own <span>`)
        }
    }
    assert.deepEqual(wrong, [], `a form did not migrate:\n${wrong.join('\n')}`)
})

test('every field is marked the way the product decision says', () => {
    const wrong = []
    for (const { file, path } of files) {
        if (file === 'ui/FieldLabel.tsx') continue
        const decided = FIELDS[file]
        const fields = fieldsOf(readFileSync(path, 'utf8'), file)
        if (!decided) {
            if (fields.length > 0) {
                wrong.push(`${file}: ${fields.length} labelled field(s) with no entry in the table`)
            }
            continue
        }
        const optionalFields = []
        for (const field of fields) {
            const want = decided[field.text]
            if (want === undefined) {
                wrong.push(`${file}: "${field.text}" is not classified in the table`)
                continue
            }
            if (want === 'optional') {
                optionalFields.push(field.text)
                if (!field.marked) wrong.push(`${file}: "${field.text}" is optional but says nothing`)
            }
            if (want === 'required' && field.marked) {
                wrong.push(`${file}: "${field.text}" is required but carries a marker`)
            }
        }
        // The field list itself has to match, so a deleted or renamed field cannot
        // leave a stale decision behind that the next form then silently reuses.
        for (const text of Object.keys(decided)) {
            if (!fields.some((field) => field.text === text)) {
                wrong.push(`${file}: "${text}" is in the table but not in the form`)
            }
        }
        // The literal rule: a form with optional fields marks them.
        const marks = fields.filter((field) => field.marked)
        if (optionalFields.length > 0 && marks.length === 0) {
            wrong.push(`${file}: has optional fields but marks none of them`)
        }
    }
    assert.deepEqual(wrong, [], `the label convention is broken:\n${wrong.join('\n')}`)
})
