import { AppPasswords } from '../ui/AppPasswords'
import { Appearance } from './Appearance'
import { MailServer } from './MailServer'

/**
 * Settings. The mail server first: an account that reads no mail has nothing to
 * show before this form is filled in (#83). Appearance next, then the app
 * passwords a person mints for a mail client.
 */
export function Settings() {
  return (
    <div className="settings">
      <MailServer />
      <Appearance />
      <AppPasswords />
    </div>
  )
}
