import { AppPasswords } from '../ui/AppPasswords'
import { Appearance } from './Appearance'
import { Filters } from './Filters'
import { MailServer } from './MailServer'
import { Signature } from './Signature'
import { Vacation } from './Vacation'

/**
 * Settings. The mail server first: an account that reads no mail has nothing to
 * show before this form is filled in (#83). Then the two things that act on mail
 * as it arrives (#89): the filters that file it, and the vacation responder that
 * answers it. Appearance next, then the signature the composer shows, then the app
 * passwords a person mints for a mail client.
 */
export function Settings() {
  return (
    <div className="settings">
      <MailServer />
      <Filters />
      <Vacation />
      <Appearance />
      <Signature />
      <AppPasswords />
    </div>
  )
}
