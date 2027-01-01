/**
 * What others need to know about the object that stands for the product. To change it, only
 * this folder changes: these facts, `Stage.astro` for the home page, `Still.astro` for a
 * picture of it, `Story.astro` for where it comes from and `RoadmapDrawing.astro` for the
 * roadmap. Nobody outside imports from a folder in here.
 */
interface Picture {
  src: string;
  alt: string;
  width: number;
  height: number;
}

/** The page that tells where the object comes from. */
export const story = {
  href: "/story",
  label: "The story behind it",
  title: "The story behind the levers of Verdict",
  description:
    "Why Verdict stands on a row of railway levers: a block of wood in 1855, an inspector who didn’t trust memory, and a junction where nobody paid for the lock.",
};

/** For shared links. */
export const share: { home: Picture; story: Picture } = {
  home: {
    src: "/home.png",
    alt: "A row of steel levers. Your agent quotes a line that isn’t in the file, so the red lever for the merge is locked. The answer is no.",
    width: 1200,
    height: 630,
  },
  story: {
    src: "/story.png",
    alt: "A row of steel levers. Bars with red ends hold the last one, which is red.",
    width: 1200,
    height: 630,
  },
};
