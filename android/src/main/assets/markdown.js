// Render only local markup. Message content must never load a remote asset
// or create an interactive element in the native bridge's document.
const markdown=window.markdownit({html:false,breaks:true,linkify:false,typographer:false});
const mdRules=markdown.renderer.rules;
mdRules.text=(tokens,index)=>markdown.utils.escapeHtml(tokens[index].content)
  .replace(/(^|[\s(（，。])@([\w\u4e00-\u9fa5.-]+)/g,'$1<span class="mention">@$2</span>');
mdRules.image=(tokens,index)=>escapeHtml(tokens[index].content||t('图片','Image'));
mdRules.link_open=()=>'<span class="md-link">';
mdRules.link_close=()=>'</span>';
mdRules.table_open=()=>'<div class="md-scroll"><table>';
mdRules.table_close=()=>'</table></div>';

const rendered=new Map();
let renderedSize=0;
function clearMarkdown(){
  rendered.clear();
  renderedSize=0;
}
function fmt(text){
  text=String(text||'');
  if(rendered.has(text)) return rendered.get(text);
  let body;
  try{
    body=markdown.render(text);
  }catch{
    body=escapeHtml(text).replace(/\n/g,'<br>');
  }
  const html='<div class="markdown">'+body+'</div>';
  const size=text.length+html.length;
  if(size<=2000000){
    while(rendered.size>=180||renderedSize+size>2000000){
      const key=rendered.keys().next().value;
      renderedSize-=key.length+rendered.get(key).length;
      rendered.delete(key);
    }
    rendered.set(text,html);
    renderedSize+=size;
  }
  return html;
}
