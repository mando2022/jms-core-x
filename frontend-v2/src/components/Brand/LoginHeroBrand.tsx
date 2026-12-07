type Props = {
  /** Small label above the brand title (matches sidebar) */
  org?: string;
  /** Main brand title */
  title?: string;
  /** Secondary line under the title (e.g. SIGN IN) */
  subtitle?: string;
  /** Tagline block (matches sidebar) */
  tagline?: string;
};

export default function LoginHeroBrand({
  org = "JMS",
  title = "Core-X",
  subtitle = "SIGN IN",
  tagline = "NETWORK OPERATIONS\nCONSOLE",
}: Props) {
  const taglineLines = tagline.split("\n");

  return (
    <div className="corexLoginBrandHero" aria-label="Core-X brand">
      <div className="corexLogoMark" aria-hidden="true">
        <svg viewBox="0 0 96 96" width="96" height="96" focusable="false">
          <defs>
            <linearGradient id="corex-grad" x1="0" y1="0" x2="1" y2="1">
              <stop offset="0%" stopColor="#8ab4ff" stopOpacity="1" />
              <stop offset="55%" stopColor="#5eead4" stopOpacity="0.9" />
              <stop offset="100%" stopColor="#a78bfa" stopOpacity="0.85" />
            </linearGradient>
            <filter id="corex-glow" x="-50%" y="-50%" width="200%" height="200%">
              <feGaussianBlur stdDeviation="2.8" result="blur" />
              <feMerge>
                <feMergeNode in="blur" />
                <feMergeNode in="SourceGraphic" />
              </feMerge>
            </filter>
          </defs>

          {/* outer ring */}
          <circle
            className="corexRing corexRingOuter"
            cx="48"
            cy="48"
            r="30"
            fill="none"
            stroke="url(#corex-grad)"
            strokeWidth="3.2"
            strokeLinecap="round"
            filter="url(#corex-glow)"
          />
          {/* dashed orbit */}
          <circle
            className="corexRing corexRingDash"
            cx="48"
            cy="48"
            r="22"
            fill="none"
            stroke="rgba(248,250,252,0.40)"
            strokeWidth="2"
            strokeDasharray="2 7"
            strokeLinecap="round"
          />
          {/* core X */}
          <path
            className="corexX"
            d="M32 32 L64 64 M64 32 L32 64"
            stroke="rgba(248,250,252,0.92)"
            strokeWidth="7"
            strokeLinecap="round"
            filter="url(#corex-glow)"
          />
        </svg>

        <span className="corexSheen" aria-hidden="true" />
        <span className="corexParticles" aria-hidden="true">
          {Array.from({ length: 12 }).map((_, i) => (
            <span key={i} className="corexParticle" style={{ ["--i" as any]: i }} />
          ))}
        </span>
      </div>

      <div className="corexLoginBrandText">
        <div className="corexBrandJMS">{org}</div>

        <div className="corexBrandTitle" aria-label={title}>
          <span className="corexBrandCore">Core-</span>
          <span className="corexBrandX">X</span>
          <span className="corexBrandShine" aria-hidden />
        </div>

        <div className="corexBrandTag">
          {taglineLines.map((line, idx) => (
            <div key={idx}>{line}</div>
          ))}
        </div>

        <div className="corexLoginBrandSubtitle">{subtitle}</div>
      </div>
    </div>
  );
}
