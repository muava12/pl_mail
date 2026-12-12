import { Component, type ErrorInfo, type ReactNode } from 'react'

type Props = {
  /** The address of the screen inside the boundary, shown with the error. */
  route: string
  children: ReactNode
}

type State = {
  error: Error | null
}

/**
 * One screen's last line of defence (#104). A throw inside the router used to
 * take the whole page with it: React unmounts the tree, the body keeps the
 * height of nothing, and the person sees a blank screen with no way back.
 *
 * Here the shell stays — top bar, sidebar, calendar — and the screen that threw
 * says which address broke and offers a reload. The error is never swallowed:
 * it reaches the console with the component stack React gives us.
 *
 * App remounts this on every navigation, so walking away from a broken screen
 * clears it.
 */
export class RouteBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(
      `plMail: the screen at ${this.props.route} threw and was replaced by the error card.`,
      error,
      info.componentStack,
    )
  }

  render() {
    const { error } = this.state
    if (!error) return this.props.children

    return (
      <div className="route-error" role="alert">
        <h2 className="route-error-title">This screen stopped working</h2>
        <p className="route-error-route">
          <code>{this.props.route}</code>
        </p>
        <p className="route-error-message">{error.message}</p>
        <button className="btn-primary" type="button" onClick={() => window.location.reload()}>
          Reload
        </button>
      </div>
    )
  }
}
