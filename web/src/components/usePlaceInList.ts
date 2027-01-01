import { useEffect, useLayoutEffect } from "react";
import { useLocation, useNavigationType } from "react-router";

/** How far down the user was in each list, by its entry in the history of the browser. */
const places = new Map<string, number>();

/**
 * Brings the user who comes back to a list to the place where they left it. The browser cannot do that by itself, because the rows are
 * only there once the server has answered.
 */
export function usePlaceInList(isLoaded: boolean): void {
  const { key } = useLocation();
  const isBack = useNavigationType() === "POP";
  // It must stop before the browser moves up because the next page is shorter.
  useLayoutEffect(() => {
    if (!isLoaded) return;
    const note = () => void places.set(key, window.scrollY);
    window.addEventListener("scroll", note, { passive: true });
    return () => window.removeEventListener("scroll", note);
  }, [key, isLoaded]);
  useEffect(() => {
    const place = places.get(key);
    if (isLoaded && isBack && place !== undefined) window.scrollTo(0, place);
  }, [key, isBack, isLoaded]);
}
