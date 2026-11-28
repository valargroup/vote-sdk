import { useEffect, useState } from "react";
import * as chainApi from "../api/chain";

/**
 * Reports whether the chain has proxy delegation enabled (capability field
 * 4): null while the capabilities load, and false when they fail to load.
 */
export function useProxyDelegationSupported(): boolean | null {
  const [supported, setSupported] = useState<boolean | null>(null);
  useEffect(() => {
    let cancelled = false;
    chainApi
      .getProtocolCapabilities()
      .then((capabilities) => !cancelled && setSupported(chainApi.supportsProxyDelegation(capabilities)))
      .catch(() => !cancelled && setSupported(false));
    return () => {
      cancelled = true;
    };
  }, []);
  return supported;
}
