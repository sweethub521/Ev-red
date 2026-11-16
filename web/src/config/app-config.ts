import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "Ev-red",
  version: packageJson.version,
  copyright: `© ${currentYear}, Ev-red.`,
  meta: {
    title: "Ev-red — 红队竞赛控制台",
    description: "面向授权红队演练与攻防比赛的指挥控制台",
  },
};
