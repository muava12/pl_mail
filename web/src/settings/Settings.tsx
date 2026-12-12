import { AppPasswords } from '../ui/AppPasswords'
import { Accounts } from './Accounts'
import { Appearance } from './Appearance'
import { Filters } from './Filters'
import { Integrations } from './Integrations'
import { Signature } from './Signature'
import { Vacation } from './Vacation'

/**
 * Settings. The accounts first: an account with no mail server has nothing to show
 * before its form is filled in, and a second mailbox is added here (#93, #83). Then
 * the two things that act on mail as it arrives (#89): the filters that file it,
 * and the vacation responder that answers it. The integrations are the server's own
 * OAuth clients, one provider at a time (#94): a card that says what is still
 * missing is cheaper than a connect button that fails at Google. Appearance next,
 * then the signature the composer shows, then the app passwords a person mints for
 * a mail client.
 */
export function Settings() {
  return (
    <div className="settings">
      <Accounts />
      <Filters />
      <Vacation />
      <Integrations />
      <Appearance />
      <Signature />
      <AppPasswords />
    </div>
  )
}
