import { AppPasswords } from '../ui/AppPasswords'
import { Appearance } from './Appearance'

/**
 * Settings. Appearance first, because it is what a person comes here for after
 * signing in; the app passwords they mint for a mail client sit below it.
 */
export function Settings() {
  return (
    <div className="settings">
      <Appearance />
      <AppPasswords />
    </div>
  )
}
