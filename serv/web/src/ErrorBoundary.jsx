import React from "react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";

class ErrorBoundary extends React.Component {
  constructor(props) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error) {
    return { hasError: true, error };
  }

  componentDidCatch(error, errorInfo) {
    console.error("DeepORG console error:", error, errorInfo);
  }

  handleRetry = () => {
    this.setState({ hasError: false, error: null });
  };

  render() {
    if (this.state.hasError) {
      return (
        <main className="ui-standalone">
          <Alert variant="destructive">
            <h1 className="text-lg font-semibold">Something went wrong</h1>
            <AlertDescription>{this.state.error?.message || "An unexpected error occurred"}</AlertDescription>
            <Button type="button" variant="outline" className="justify-self-start" onClick={this.handleRetry}>Retry</Button>
          </Alert>
        </main>
      );
    }

    return this.props.children;
  }
}

export default ErrorBoundary;
