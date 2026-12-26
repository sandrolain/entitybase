import { useCallback, useReducer } from "react";

export interface TextState {
  text: string;
  caret: number;
  /** The published version this text started from. */
  base: number;
}

interface History {
  past: TextState[];
  present: TextState;
  future: TextState[];
  typedAt: number | null;
  /** Grows when the text changes without typing, to put the caret back. */
  moves: number;
}

type Action =
  | { type: "change"; next: TextState; typedAt: number | null }
  | { type: "undo" | "redo" };

const LIMIT = 100;
const TYPING_PAUSE = 1000;

export function historyReducer(state: History, action: Action): History {
  const { past, present, future } = state;
  if (action.type === "change") {
    const { next, typedAt } = action;
    if (next.text === present.text && next.base === present.base) return state;
    const joined =
      typedAt !== null &&
      state.typedAt !== null &&
      typedAt - state.typedAt < TYPING_PAUSE;
    return {
      past: joined ? past : [...past, present].slice(-LIMIT),
      present: next,
      future: [],
      typedAt,
      moves: state.moves,
    };
  }
  const undo = action.type === "undo";
  const target = undo ? past.at(-1) : future[0];
  if (!target) return state;
  return {
    past: undo ? past.slice(0, -1) : [...past, present],
    present: target,
    future: undo ? [present, ...future] : future.slice(1),
    typedAt: null,
    moves: state.moves + 1,
  };
}

export function useTextHistory(initial: TextState) {
  const [state, dispatch] = useReducer(historyReducer, {
    past: [],
    present: initial,
    future: [],
    typedAt: null,
    moves: 0,
  });
  return {
    ...state.present,
    moves: state.moves,
    canUndo: state.past.length > 0,
    canRedo: state.future.length > 0,
    change: useCallback(
      (next: TextState, typing = false) =>
        dispatch({
          type: "change",
          next,
          typedAt: typing ? Date.now() : null,
        }),
      [],
    ),
    undo: useCallback(() => dispatch({ type: "undo" }), []),
    redo: useCallback(() => dispatch({ type: "redo" }), []),
  };
}
