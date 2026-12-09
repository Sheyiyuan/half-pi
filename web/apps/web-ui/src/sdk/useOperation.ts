import { useRef, useState } from "react";
import { errorCode, errorMessage } from "./presentation";

export function useOperation() {
  const locked = useRef(false);
  const [busy, setBusy] = useState(false);
  const [issue, setIssue] = useState<string>();
  async function run<T>(action: () => Promise<T>, onError = (code: string) => errorMessage(code)): Promise<T | undefined> {
    if (locked.current) return;
    locked.current = true;
    setBusy(true);
    setIssue(undefined);
    try {
      return await action();
    } catch (error) {
      setIssue(onError(errorCode(error)));
    } finally {
      locked.current = false;
      setBusy(false);
    }
  }
  return { busy, issue, run };
}
