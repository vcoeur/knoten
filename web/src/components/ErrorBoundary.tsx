import { Component, type ReactNode } from "react";
import { Failure } from "./basics";

/** Shows that a page has failed, instead of an empty window. The text of a note is not in the page, so it stays. */
export class ErrorBoundary extends Component<{ children: ReactNode }, { error: unknown }> {
  state = { error: null };

  static getDerivedStateFromError(error: unknown) {
    return { error };
  }

  render() {
    if (this.state.error === null) return this.props.children;
    return <Failure error={this.state.error} onRetry={() => this.setState({ error: null })} />;
  }
}
